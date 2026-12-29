package server

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"connectrpc.com/connect"
	"gopkg.in/yaml.v3"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/auth"
	"github.com/at-ishikawa/langner/internal/datasync"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// requireUserID returns the authenticated caller's id, or a CodeUnauthenticated
// error. All per-user-notebook RPCs are owner-scoped, so a real userID > 0 is
// mandatory (the auth interceptor already guarantees it in a gated deployment;
// this is defense in depth for the RPC boundary).
func requireUserID(ctx context.Context) (int64, error) {
	userID, ok := auth.UserIDFromContext(ctx)
	if !ok || userID <= 0 {
		return 0, connect.NewError(connect.CodeUnauthenticated, fmt.Errorf("authentication required"))
	}
	return userID, nil
}

// indexMeta is the subset of an index.yml the push handler reads to record
// provenance on the notebooks row and to rewrite the notebook's identity.
type indexMeta struct {
	ID   string `yaml:"id"`
	Kind string `yaml:"kind"`
	Name string `yaml:"name"`
}

// findIndexFile returns the bundle's index.yml content, or ok=false.
func findIndexFile(files []notebook.NotebookFile) (notebook.NotebookFile, bool) {
	for _, f := range files {
		if filepath.Base(f.Path) == "index.yml" {
			return f, true
		}
	}
	return notebook.NotebookFile{}, false
}

// rewriteTopLevelID replaces the first top-level `id:` line in an index.yml with
// the server-minted nb_ id, preserving the rest of the bytes (the content hash
// covers the bundle as stored). The app owns notebook identity
// (design §6): whatever `id:` the author wrote is ignored for identity.
func rewriteTopLevelID(content []byte, newID string) []byte {
	lines := strings.Split(string(content), "\n")
	for i, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		// top-level (unindented) id: key only
		if line == trimmed && (strings.HasPrefix(trimmed, "id:") || strings.HasPrefix(trimmed, "id :")) {
			lines[i] = "id: " + newID
			return []byte(strings.Join(lines, "\n"))
		}
	}
	// No id: line — prepend one so the notebook has an identity.
	return []byte("id: " + newID + "\n" + string(content))
}

// PushNotebook validates + stores a user-authored notebook bundle: it mints an
// nb_ id (create) or confirms ownership (update), parses the bundle, stores its
// content rows + a private ownership row transactionally, then creates the
// notes its words need so the notebook is immediately quizzable by the caller.
// Private by default. The response says whether the push created, updated or
// left the notebook unchanged, how an existing notebook was matched, and what
// changed per kind of item.
func (h *NotebookHandler) PushNotebook(
	ctx context.Context,
	req *connect.Request[apiv1.PushNotebookRequest],
) (*connect.Response[apiv1.PushNotebookResponse], error) {
	userID, err := requireUserID(ctx)
	if err != nil {
		return nil, err
	}
	if h.db == nil || h.store == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, fmt.Errorf("per-user notebooks require a configured database"))
	}
	msg := req.Msg
	if len(msg.Files) == 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("no files in push"))
	}
	requestedVisibility := strings.TrimSpace(msg.Visibility)
	if requestedVisibility != "" && requestedVisibility != notebook.VisibilityPublic && requestedVisibility != notebook.VisibilityPrivate {
		return nil, visibilityError(ctx, connect.CodeInvalidArgument,
			apperr.Errorf(apperr.NotebookVisibilityInvalid, "push visibility %q", requestedVisibility))
	}

	// A composite push (kind == compositeKind) carries files whose path is
	// prefixed with their family bucket ("definitions/index.yml",
	// "etymology/origins.yml"), so one notebook id can span several families
	// exactly like the filesystem catalog (design §13). A single-family push
	// leaves paths unprefixed and derives the family from kind at storage time.
	composite := strings.TrimSpace(msg.Kind) == compositeKind
	files := make([]notebook.NotebookFile, 0, len(msg.Files))
	for _, f := range msg.Files {
		p := filepath.ToSlash(f.Path)
		nf := notebook.NotebookFile{Path: p, Content: f.Content}
		if composite {
			seg, rest, ok := strings.Cut(p, "/")
			if !ok || !knownFamily(seg) {
				return nil, connect.NewError(connect.CodeInvalidArgument,
					fmt.Errorf("composite push file %q must live under a family dir (definitions/, etymology/, stories/, …)", p))
			}
			nf.Family = seg
			nf.Path = rest
		}
		files = append(files, nf)
	}
	indexFile, ok := findIndexFile(files)
	if !ok {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("bundle has no index.yml"))
	}
	var meta indexMeta
	if err := yaml.Unmarshal(indexFile.Content, &meta); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("parse index.yml: %w", err))
	}

	// Resolve the notebook id (create-or-update). Policy: a fresh push MINTS a
	// new nb_ id and ignores the author's declared id (ids are server-owned for
	// new notebooks). It UPDATES an existing notebook in place — preserving its id
	// (so learning history stays attached) and source ('shipped' stays 'shipped')
	// — in three cases, in order: (1) an explicit --id the caller owns; (2) a
	// declared id that already exists and the caller owns (a claimed shipped
	// notebook); (3) the caller already owns exactly one notebook with the SAME
	// display name (the natural "edit and re-push" workflow — re-pushing an
	// updated bundle updates that notebook instead of creating a same-named
	// duplicate). Only when none of these match does push mint a fresh id.
	declaredID := strings.TrimSpace(meta.ID)
	notebookID := strings.TrimSpace(msg.NotebookId)
	storedSource := "user"
	visibility := notebook.VisibilityPrivate
	// matchedBy records which of the three cases picked an existing notebook;
	// it stays UNSPECIFIED when the push mints a new one.
	var matchedBy apiv1.PushMatch

	// Display name (used both as the stored name and as the name-match key).
	name := meta.Name
	if strings.TrimSpace(name) == "" {
		name = strings.TrimSpace(msg.Name)
	}

	// claimExisting resolves id as an update target: (claimed=true) when it
	// exists and the caller owns it (adopting its source/visibility), an error
	// when it exists but belongs to someone else, (claimed=false) when absent.
	claimExisting := func(id string) (bool, error) {
		owner, source, vis, found, gerr := h.store.GetNotebookOwnership(ctx, id)
		if gerr != nil {
			return false, connect.NewError(connect.CodeInternal, gerr)
		}
		if !found {
			return false, nil
		}
		if owner == nil || *owner != userID {
			return false, connect.NewError(connect.CodePermissionDenied, fmt.Errorf("not the owner of %s", id))
		}
		notebookID = id
		if s := strings.TrimSpace(source); s != "" {
			storedSource = s
		}
		visibility = vis
		return true, nil
	}

	// claimByName resolves an update target by display name among the caller's
	// OWN notebooks. 0 matches → (claimed=false, mint a fresh id). Exactly 1 →
	// update it in place. >1 → the name is already ambiguous (a pre-existing
	// duplicate), so refuse and point at --id / delete rather than guess which to
	// overwrite. Name-matching is what makes an edited bundle re-push update the
	// same notebook instead of creating a second one with the same name.
	claimByName := func(displayName string) (bool, error) {
		if strings.TrimSpace(displayName) == "" {
			return false, nil
		}
		owned, lerr := h.store.ListUserNotebooks(ctx, userID)
		if lerr != nil {
			return false, connect.NewError(connect.CodeInternal, lerr)
		}
		var matched []notebook.UserNotebook
		for _, n := range owned {
			if n.DisplayName == displayName {
				matched = append(matched, n)
			}
		}
		switch len(matched) {
		case 0:
			return false, nil
		case 1:
			notebookID = matched[0].NotebookID
			if s := strings.TrimSpace(matched[0].Source); s != "" {
				storedSource = s
			}
			visibility = matched[0].Visibility
			return true, nil
		default:
			return false, connect.NewError(connect.CodeFailedPrecondition,
				fmt.Errorf("you have %d notebooks named %q; re-push with --id <nb_id> to pick one, or delete the duplicate with `langner notebooks delete <nb_id>`", len(matched), displayName))
		}
	}

	switch {
	case notebookID != "":
		claimed, cerr := claimExisting(notebookID)
		if cerr != nil {
			return nil, cerr
		}
		if !claimed {
			return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("notebook %s not found", notebookID))
		}
		matchedBy = apiv1.PushMatch_PUSH_MATCH_EXPLICIT_ID
	default:
		// No explicit --id: try a declared id the caller owns (claimed shipped
		// notebook), else match by display name, else mint a fresh id.
		claimed := false
		if declaredID != "" {
			c, cerr := claimExisting(declaredID)
			if cerr != nil {
				return nil, cerr
			}
			claimed = c
			if claimed {
				matchedBy = apiv1.PushMatch_PUSH_MATCH_DECLARED_ID
			}
		}
		if !claimed {
			c, cerr := claimByName(name)
			if cerr != nil {
				return nil, cerr
			}
			claimed = c
			if claimed {
				matchedBy = apiv1.PushMatch_PUSH_MATCH_DISPLAY_NAME
			}
		}
		if !claimed {
			if notebookID, err = notebook.MintNotebookID(); err != nil {
				return nil, connect.NewError(connect.CodeInternal, err)
			}
		}
	}

	if requestedVisibility != "" {
		visibility = requestedVisibility
	}

	// An update checks, before anything is written, that a bundle pushed
	// with --id is not another notebook of the caller's pushed into this one
	// by mistake, and notes a display name that replaces the stored one.
	var notices []string
	if matchedBy != apiv1.PushMatch_PUSH_MATCH_UNSPECIFIED {
		explicitDeclaredID := ""
		if matchedBy == apiv1.PushMatch_PUSH_MATCH_EXPLICIT_ID {
			explicitDeclaredID = declaredID
		}
		if notices, err = h.checkPushTarget(ctx, userID, explicitDeclaredID, notebookID, name, msg.ForceId); err != nil {
			return nil, err
		}
	}

	// Rewrite the index.yml id to the minted/confirmed nb_ id so display,
	// storage, and lookup stay symmetric (learning-history invariant L3).
	for i := range files {
		if filepath.Base(files[i].Path) == "index.yml" {
			files[i].Content = rewriteTopLevelID(files[i].Content, notebookID)
		}
	}

	kind := meta.Kind
	if strings.TrimSpace(kind) == "" {
		kind = strings.TrimSpace(msg.Kind)
	}
	if composite {
		// Family placement is per-file for a composite notebook; the single
		// `kind` column would mislabel it, so leave it empty (display only).
		kind = ""
	}

	// A single-family push's files live in the family its kind names.
	for i := range files {
		if strings.TrimSpace(files[i].Family) == "" {
			files[i].Family = notebook.FamilyForKind(kind)
		}
	}
	content, err := notebook.ParseBundle(notebookID, files)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("parse notebook: %w", err))
	}

	nb := notebook.UserNotebook{
		NotebookID:  notebookID,
		OwnerUserID: &userID,
		Visibility:  visibility,   // private on create, preserved on update, unless requested
		Source:      storedSource, // 'user' on create; preserved ('shipped') on update
		Kind:        kind,
		DisplayName: name,
		ContentHash: notebook.HashBundle(files),
		ByteSize:    notebook.BundleBytes(files),
	}
	// Report what the push does before writing: a claimed notebook already
	// stored at this bundle hash (rows built from it) is UNCHANGED and is not
	// rewritten; otherwise diff the stored content (read-only) against the
	// pushed content and store it. A push that would drop families of the
	// stored notebook is refused unless it asks to replace them.
	action := apiv1.PushAction_PUSH_ACTION_CREATED
	var changes []notebook.ContentChange
	if matchedBy != apiv1.PushMatch_PUSH_MATCH_UNSPECIFIED {
		current, cerr := h.store.ContentCurrent(ctx, notebookID, nb.ContentHash)
		if cerr != nil {
			return nil, pushCompareError(ctx, apperr.PushContentCheckFailed, cerr, notebookID)
		}
		action = apiv1.PushAction_PUSH_ACTION_UPDATED
		if current {
			action = apiv1.PushAction_PUSH_ACTION_UNCHANGED
		}
	}
	if action != apiv1.PushAction_PUSH_ACTION_UNCHANGED {
		// A minted id has no stored content: everything is added.
		stored := notebook.NotebookContent{ID: notebookID}
		if action == apiv1.PushAction_PUSH_ACTION_UPDATED {
			var lerr error
			if stored, _, lerr = h.store.LoadContent(ctx, notebookID); lerr != nil {
				return nil, pushCompareError(ctx, apperr.PushCompareFailed, lerr, notebookID)
			}
		}
		dropped := missingFamilies(stored, content)
		if len(dropped) > 0 && !msg.ReplaceFamilies {
			return nil, familiesMissingError(ctx, notebookID, stored, content, dropped)
		}
		if changes, err = notebook.DiffContent(stored, content); err != nil {
			return nil, pushCompareError(ctx, apperr.PushCompareFailed, err, notebookID)
		}
		if len(dropped) > 0 {
			changes = append([]notebook.ContentChange{{Kind: notebook.DiffKindFamilies, Removed: dropped}}, changes...)
		}
	}

	// Store the content and remove the word links it no longer has, in one
	// transaction. An UNCHANGED push writes no content, but still removes
	// stale links, so links an earlier push left behind are repaired.
	var removedLinks []string
	if action == apiv1.PushAction_PUSH_ACTION_UNCHANGED {
		removedLinks, err = h.store.PruneContentLinks(ctx, content)
	} else {
		removedLinks, err = h.store.PushBundle(ctx, nb, content)
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New(failureMessage(ctx,
			"Couldn't store the notebook; nothing was changed.", apperr.PushStoreFailed, err, "notebook_id", notebookID)))
	}
	if len(removedLinks) > 0 {
		changes = append(changes, notebook.ContentChange{Kind: notebook.DiffKindLinks, Removed: removedLinks})
	}

	// Create the notes the notebook's words need so it is quizzable and its
	// learning logs resolve. Additive: existing notes are kept. Runs for an
	// UNCHANGED push too, so notes missing for any reason are still created.
	importedNotes, ierr := datasync.EnsureContentNotes(ctx, h.db, content)
	if ierr != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("import notebook: %w", ierr))
	}

	return connect.NewResponse(&apiv1.PushNotebookResponse{
		NotebookId:   notebookID,
		ImportedRows: map[string]int32{"notes": int32(importedNotes)},
		Action:       action,
		MatchedBy:    matchedBy,
		Changes:      pushChanges(changes),
		Notices:      notices,
	}), nil
}

// checkPushTarget runs the checks of a push that updates an existing
// notebook, before anything is written. declaredID is the id the bundle
// declares when it is pushed with --id (empty otherwise). A bundle whose index.yml
// declares ANOTHER notebook the caller owns is refused (it is that notebook's
// folder pushed into the wrong id) unless force is set; a declared id that is
// not one of the caller's notebooks is allowed, since that is how a notebook
// whose id was minted at first push is re-pushed. The returned notices say
// which id check applied and whether the bundle's display name replaces the
// stored one.
func (h *NotebookHandler) checkPushTarget(ctx context.Context, userID int64, declaredID, targetID, name string, force bool) ([]string, error) {
	owned, err := h.store.ListUserNotebooks(ctx, userID)
	if err != nil {
		return nil, pushCompareError(ctx, apperr.PushCompareFailed, err, targetID)
	}
	byID := make(map[string]notebook.UserNotebook, len(owned))
	for _, n := range owned {
		byID[n.NotebookID] = n
	}

	var notices []string
	if declaredID != "" && declaredID != targetID {
		declared, isOwned := byID[declaredID]
		switch {
		case !isOwned:
			notices = append(notices, fmt.Sprintf("the bundle declares id %q, which is not one of your notebooks; pushed into %q", declaredID, targetID))
		case force:
			notices = append(notices, fmt.Sprintf("--force-id: pushed into %q although the bundle declares your notebook %q (%q)", targetID, declaredID, declared.DisplayName))
		default:
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New(failureMessage(ctx,
				fmt.Sprintf("The bundle declares id %q, which is your notebook %q; refusing to push it into %q. Pass --id %s, or --force-id to overwrite anyway.",
					declaredID, declared.DisplayName, targetID, declaredID),
				apperr.PushDeclaredIDMismatch, errors.New("declared id is another owned notebook"),
				"notebook_id", targetID, "declared_id", declaredID)))
		}
	}
	if stored := byID[targetID].DisplayName; stored != "" && strings.TrimSpace(name) != "" && name != stored {
		notices = append(notices, fmt.Sprintf("display name %q replaces the stored name %q", name, stored))
	}
	return notices, nil
}

// missingFamilies returns the families the stored content has and the pushed
// content lacks, sorted.
func missingFamilies(stored, pushed notebook.NotebookContent) []string {
	have := make(map[string]bool, len(pushed.Families))
	for _, f := range pushed.Families {
		have[f.Family] = true
	}
	var missing []string
	for _, f := range stored.Families {
		if !have[f.Family] {
			missing = append(missing, f.Family)
		}
	}
	sort.Strings(missing)
	return missing
}

// familiesMissingError refuses a push whose bundle omits families of the
// stored notebook: storing it would delete them, and every word in them would
// disappear from the quizzes.
func familiesMissingError(ctx context.Context, notebookID string, stored, pushed notebook.NotebookContent, missing []string) *connect.Error {
	all := make(map[string]bool)
	for _, f := range append(append([]notebook.FamilyContent{}, stored.Families...), pushed.Families...) {
		all[f.Family] = true
	}
	layout := make([]string, 0, len(all))
	for f := range all {
		layout = append(layout, f+"/")
	}
	sort.Strings(layout)
	families := "the " + strings.Join(missing, ", ") + " family"
	if len(missing) > 1 {
		families += "ies"
	}
	summary := fmt.Sprintf("Notebook %q also has %s, which this bundle doesn't include; pushing it would delete %s and its words. "+
		"Push the notebook's folder with every family (%s), or pass --replace-families to drop it on purpose.",
		notebookID, families, families, strings.Join(layout, ", "))
	return connect.NewError(connect.CodeFailedPrecondition, errors.New(failureMessage(ctx, summary,
		apperr.PushFamiliesMissing, errors.New("bundle omits stored families"),
		"notebook_id", notebookID, "missing_families", missing)))
}

// pushChangeSamples caps the item keys a PushChange lists per bucket, so the
// response stays small however much a push changes; the counts are exact.
const pushChangeSamples = 5

// pushChanges converts a content diff to the response's per-kind summary.
func pushChanges(changes []notebook.ContentChange) []*apiv1.PushChange {
	samples := func(keys []string) []string {
		if len(keys) > pushChangeSamples {
			return keys[:pushChangeSamples]
		}
		return keys
	}
	out := make([]*apiv1.PushChange, 0, len(changes))
	for _, c := range changes {
		out = append(out, &apiv1.PushChange{
			Kind:           c.Kind,
			Added:          int32(len(c.Added)),
			Changed:        int32(len(c.Changed)),
			Removed:        int32(len(c.Removed)),
			AddedSamples:   samples(c.Added),
			ChangedSamples: samples(c.Changed),
			RemovedSamples: samples(c.Removed),
		})
	}
	return out
}

// pushCompareError is the error for a push that couldn't compare the bundle
// with the stored notebook: a plain message with the error code for the
// caller, the detail in the server log. Nothing was written.
func pushCompareError(ctx context.Context, code apperr.Code, err error, notebookID string) *connect.Error {
	return connect.NewError(connect.CodeInternal, errors.New(failureMessage(ctx,
		"Couldn't compare the notebook with the version on the server; nothing was changed.", code, err, "notebook_id", notebookID)))
}

// compositeKind is the reserved PushNotebookRequest.kind sentinel signaling a
// multi-family bundle whose file paths are family-prefixed (design §13.6). It is
// not a real notebook kind.
const compositeKind = "composite"

// knownFamily reports whether seg is a ContentDirs family bucket name — the set
// a composite push's path prefix must name.
func knownFamily(seg string) bool {
	switch seg {
	case "stories", "journals", "flashcards", "books", "definitions", "etymology", "grammars":
		return true
	}
	return false
}

// PullNotebook returns an owned notebook as YAML files rendered from its stored
// content (owner-only, gated by the same VisibleNotebookIDs predicate). A
// notebook with several families returns each file under its family folder,
// the layout a composite push takes.
func (h *NotebookHandler) PullNotebook(
	ctx context.Context,
	req *connect.Request[apiv1.PullNotebookRequest],
) (*connect.Response[apiv1.PullNotebookResponse], error) {
	userID, err := requireUserID(ctx)
	if err != nil {
		return nil, err
	}
	if h.store == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, fmt.Errorf("per-user notebooks require a configured database"))
	}
	notebookID := req.Msg.NotebookId
	if err := h.ensureNotebookVisible(ctx, userID, notebookID); err != nil {
		return nil, err
	}
	nb, found, err := h.store.GetUserNotebook(ctx, notebookID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if !found {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("notebook %s not found", notebookID))
	}
	content, _, err := h.store.LoadContent(ctx, notebookID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	files, err := content.Bundle()
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	out := make([]*apiv1.NotebookFile, 0, len(files))
	for _, f := range files {
		p := f.Path
		if len(content.Families) > 1 {
			p = f.Family + "/" + p
		}
		out = append(out, &apiv1.NotebookFile{Path: p, Content: f.Content})
	}
	return connect.NewResponse(&apiv1.PullNotebookResponse{
		Files:       out,
		ContentHash: nb.ContentHash,
	}), nil
}

// ListMyNotebooks returns the caller's own user notebooks.
func (h *NotebookHandler) ListMyNotebooks(
	ctx context.Context,
	req *connect.Request[apiv1.ListMyNotebooksRequest],
) (*connect.Response[apiv1.ListMyNotebooksResponse], error) {
	userID, err := requireUserID(ctx)
	if err != nil {
		return nil, err
	}
	if h.store == nil {
		return connect.NewResponse(&apiv1.ListMyNotebooksResponse{}), nil
	}
	rows, err := h.store.ListUserNotebooks(ctx, userID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	entries := make([]*apiv1.ListMyNotebooksResponse_Entry, 0, len(rows))
	for _, r := range rows {
		entries = append(entries, &apiv1.ListMyNotebooksResponse_Entry{
			NotebookId: r.NotebookID,
			Name:       r.DisplayName,
			Kind:       r.Kind,
			Visibility: r.Visibility,
			ByteSize:   int32(r.ByteSize),
			UpdatedAt:  r.UpdatedAt,
		})
	}
	return connect.NewResponse(&apiv1.ListMyNotebooksResponse{Notebooks: entries}), nil
}

// DeleteNotebook permanently removes a notebook the caller owns — its content,
// per-notebook memberships, and ownership row (shared notes are left
// intact). Used to clean up duplicates. NotFound when the id doesn't exist;
// PermissionDenied when it exists but belongs to someone else.
func (h *NotebookHandler) DeleteNotebook(
	ctx context.Context,
	req *connect.Request[apiv1.DeleteNotebookRequest],
) (*connect.Response[apiv1.DeleteNotebookResponse], error) {
	userID, err := requireUserID(ctx)
	if err != nil {
		return nil, err
	}
	if h.db == nil || h.store == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, fmt.Errorf("per-user notebooks require a configured database"))
	}
	id := strings.TrimSpace(req.Msg.GetNotebookId())
	if id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("notebook_id is required"))
	}
	owner, _, _, found, gerr := h.store.GetNotebookOwnership(ctx, id)
	if gerr != nil {
		return nil, connect.NewError(connect.CodeInternal, gerr)
	}
	if !found {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("notebook %s not found", id))
	}
	if owner == nil || *owner != userID {
		return nil, connect.NewError(connect.CodePermissionDenied, fmt.Errorf("not the owner of %s", id))
	}
	if err := h.store.DeleteUserNotebook(ctx, id); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("delete notebook: %w", err))
	}
	return connect.NewResponse(&apiv1.DeleteNotebookResponse{NotebookId: id}), nil
}

const msgVisibilityFailed = "Couldn't change who sees this notebook."

// SetNotebookVisibility makes a notebook the caller owns public or private.
// The owner keeps owning it (so they can keep pushing updates); later pushes
// keep the visibility. Errors carry an NBV code: a bad request is NBV-103, an
// unknown id NBV-102, someone else's notebook NBV-101.
func (h *NotebookHandler) SetNotebookVisibility(
	ctx context.Context,
	req *connect.Request[apiv1.SetNotebookVisibilityRequest],
) (*connect.Response[apiv1.SetNotebookVisibilityResponse], error) {
	userID, err := requireUserID(ctx)
	if err != nil {
		return nil, err
	}
	id := strings.TrimSpace(req.Msg.GetNotebookId())
	visibility := strings.TrimSpace(req.Msg.GetVisibility())
	attrs := []any{"notebook_id", id, "visibility", visibility}
	if id == "" || (visibility != notebook.VisibilityPublic && visibility != notebook.VisibilityPrivate) {
		return nil, visibilityError(ctx, connect.CodeInvalidArgument,
			apperr.Errorf(apperr.NotebookVisibilityInvalid, "invalid request: notebook id %q, visibility %q", id, visibility), attrs...)
	}
	if h.store == nil {
		return nil, visibilityError(ctx, connect.CodeUnimplemented,
			apperr.Errorf(apperr.NotebookVisibilityFailed, "per-user notebooks require a configured database"), attrs...)
	}
	owner, _, _, found, err := h.store.GetNotebookOwnership(ctx, id)
	if err != nil {
		return nil, visibilityError(ctx, connect.CodeInternal, apperr.Errorf(apperr.NotebookVisibilityFailed, "%w", err), attrs...)
	}
	if !found {
		return nil, visibilityError(ctx, connect.CodeNotFound,
			apperr.Errorf(apperr.NotebookVisibilityNotFound, "notebook %s not found", id), attrs...)
	}
	if owner == nil || *owner != userID {
		return nil, visibilityError(ctx, connect.CodePermissionDenied,
			apperr.Errorf(apperr.NotebookVisibilityNotOwner, "user %d is not the owner of %s", userID, id), attrs...)
	}
	if err := h.store.SetVisibility(ctx, id, visibility); err != nil {
		return nil, visibilityError(ctx, connect.CodeInternal, apperr.Errorf(apperr.NotebookVisibilityFailed, "%w", err), attrs...)
	}
	return connect.NewResponse(&apiv1.SetNotebookVisibilityResponse{NotebookId: id, Visibility: visibility}), nil
}

// visibilityError is the RPC error for a failed visibility change: the plain
// message with its NBV code; the detail goes to the server log only.
func visibilityError(ctx context.Context, status connect.Code, err error, attrs ...any) *connect.Error {
	return connect.NewError(status, errors.New(failureMessage(ctx, msgVisibilityFailed, apperr.NotebookVisibilityFailed, err, attrs...)))
}
