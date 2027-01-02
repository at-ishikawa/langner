package clicmd

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/gen-protos/api/v1/apiv1connect"
	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// bundleFile is one resolved file of a notebook bundle, keyed by its path
// relative to the bundle root (e.g. "index.yml", "cards.yml"). For a composite
// bundle RelPath is family-prefixed ("definitions/index.yml") and Family names
// the bucket, so the server can route one id across several families (§13.6).
type bundleFile struct {
	Family  string
	RelPath string
	Content []byte
}

// compositeBundleKind is the reserved PushNotebookRequest.kind the CLI sends for
// a multi-family bundle (must match server.compositeKind). Family is then read
// from each file's path prefix, not from this field.
const compositeBundleKind = "composite"

// clientKnownFamily reports whether name is a notebook family bucket dir.
func clientKnownFamily(name string) bool {
	switch name {
	case "stories", "journals", "flashcards", "books", "definitions", "etymology", "grammars":
		return true
	}
	return false
}

// kindForFamily returns the index.yml `kind:` a family's bundle validates as, so
// a family subdir (whose own index.yml may omit kind, e.g. definitions) is
// checked through the right reader.
func kindForFamily(family string) string {
	switch family {
	case "stories":
		return "story"
	case "books":
		return "book"
	case "definitions":
		return "definitions"
	case "etymology":
		return "etymology"
	default: // flashcards / journals / grammars validate via the flashcard/story readers
		return ""
	}
}

// bundleMeta is the index.yml metadata the CLI reads to describe a bundle.
type bundleMeta struct {
	ID        string   `yaml:"id"`
	Kind      string   `yaml:"kind"`
	Name      string   `yaml:"name"`
	Notebooks []string `yaml:"notebooks"`
}

// resolveBundle reads a notebook bundle from a directory (containing index.yml)
// or a single index.yml file. It returns index.yml plus every sibling file its
// `notebooks:` list references, each with a bundle-relative path — the exact
// set the server stores and re-parses. A directory without index.yml, or a
// single non-index file, is an error (a pushable notebook needs an index.yml).
func resolveBundle(path string) ([]bundleFile, bundleMeta, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, bundleMeta{}, fmt.Errorf("stat %s: %w", path, err)
	}

	var root, indexPath string
	if info.IsDir() {
		root = path
		indexPath = filepath.Join(path, "index.yml")
	} else if filepath.Base(path) == "index.yml" {
		root = filepath.Dir(path)
		indexPath = path
	} else {
		return nil, bundleMeta{}, fmt.Errorf("point at the notebook directory (or its index.yml); %s is not an index.yml", path)
	}

	indexBytes, err := os.ReadFile(indexPath)
	if err != nil {
		return nil, bundleMeta{}, fmt.Errorf("read index.yml: %w", err)
	}
	var meta bundleMeta
	if err := yaml.Unmarshal(indexBytes, &meta); err != nil {
		return nil, bundleMeta{}, fmt.Errorf("parse index.yml: %w", err)
	}

	files := []bundleFile{{RelPath: "index.yml", Content: indexBytes}}
	seen := map[string]bool{"index.yml": true}
	for _, nb := range meta.Notebooks {
		rel := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(nb, "./")))
		if seen[rel] {
			continue
		}
		content, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			return nil, bundleMeta{}, fmt.Errorf("read referenced file %s: %w", rel, err)
		}
		files = append(files, bundleFile{RelPath: rel, Content: content})
		seen[rel] = true
	}
	return files, meta, nil
}

// resolveNotebookBundle resolves either a single-family bundle (a dir with an
// index.yml, or an index.yml file) or a COMPOSITE bundle (a parent dir with no
// top-level index.yml whose subdirs are family buckets — definitions/,
// etymology/, … — that share one id). It is the entry point `push` uses so a
// user hands a composite notebook the same way it lives on disk (§13.6).
func resolveNotebookBundle(path string) ([]bundleFile, bundleMeta, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, bundleMeta{}, fmt.Errorf("stat %s: %w", path, err)
	}
	if info.IsDir() {
		if _, e := os.Stat(filepath.Join(path, "index.yml")); e != nil {
			return resolveCompositeBundle(path) // no top-level index.yml → family subdirs
		}
	}
	return resolveBundle(path)
}

// resolveCompositeBundle reads a parent dir whose subdirs are family buckets
// (each a single-family bundle) sharing one id, validates each through its
// family's reader, and returns the union with family-prefixed paths + a
// compositeBundleKind meta. The server splits the prefix back into per-file
// families so the one id registers across several family maps (§13.2).
func resolveCompositeBundle(dir string) ([]bundleFile, bundleMeta, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, bundleMeta{}, fmt.Errorf("read %s: %w", dir, err)
	}
	var files []bundleFile
	var id, name string
	families := 0
	for _, e := range entries {
		family := e.Name()
		if !clientKnownFamily(family) {
			continue
		}
		// Stat follows a symlink, so a family folder linked in from elsewhere
		// counts like a real one (DirEntry.IsDir is false for a symlink).
		sub := filepath.Join(dir, family)
		if info, err := os.Stat(sub); err != nil || !info.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(sub, "index.yml")); err != nil {
			continue
		}
		subFiles, subMeta, err := resolveBundle(sub)
		if err != nil {
			return nil, bundleMeta{}, fmt.Errorf("family %s: %w", family, err)
		}
		// Validate each family through the reader its family expects.
		vMeta := subMeta
		if k := kindForFamily(family); k != "" {
			vMeta.Kind = k
		}
		if err := validateBundleLocally(subFiles, vMeta); err != nil {
			return nil, bundleMeta{}, fmt.Errorf("family %s: %w", family, err)
		}
		sid := strings.TrimSpace(subMeta.ID)
		if id == "" {
			id = sid
		} else if sid != id {
			return nil, bundleMeta{}, fmt.Errorf("composite families must share one id: %s declares %q but expected %q", family, sid, id)
		}
		if name == "" {
			name = subMeta.Name
		}
		for _, sf := range subFiles {
			files = append(files, bundleFile{Family: family, RelPath: family + "/" + sf.RelPath, Content: sf.Content})
		}
		families++
	}
	if families == 0 {
		return nil, bundleMeta{}, fmt.Errorf("%s has no top-level index.yml and no family subdirs (definitions/, etymology/, …) with an index.yml", dir)
	}
	if id == "" {
		return nil, bundleMeta{}, fmt.Errorf("composite notebook families must each declare the same id")
	}
	meta := bundleMeta{ID: id, Kind: compositeBundleKind, Name: name}
	// Once for the whole notebook: each family's sources, and the words its
	// flashcards and definitions families share.
	printSourceWarnings(os.Stderr, files, meta)
	return files, meta, nil
}

// validateBundleLocally parses the bundle the way the server stores it and
// reads it back through the server's Reader, catching structural errors before
// an upload. Returns a descriptive error on failure so `push` can fail fast.
func validateBundleLocally(files []bundleFile, meta bundleMeta) error {
	family := notebook.FamilyForKind(meta.Kind)
	id := meta.ID
	content, err := notebook.ParseBundle(id, bundleNotebookFiles(files, meta))
	if err != nil {
		return fmt.Errorf("parse notebook: %w", err)
	}
	reader, err := notebook.NewContentReader(context.Background(), notebook.NewMemoryContent([]notebook.NotebookContent{content}), nil)
	if err != nil {
		return fmt.Errorf("parse notebook: %w", err)
	}

	switch family {
	case notebook.FamilyDefinitions:
		if _, ok := reader.GetDefinitionsBook(id); !ok {
			return fmt.Errorf("definitions book %q has no readable sessions", id)
		}
	case notebook.FamilyStories, notebook.FamilyBooks, notebook.FamilyJournals:
		if _, ok := reader.GetEtymologyIndexes()[id]; ok {
			_, err = reader.ReadEtymologyNotebook(id)
		} else {
			_, err = reader.ReadStoryNotebooks(id)
		}
		if err != nil {
			return fmt.Errorf("read story %q: %w", id, err)
		}
	case notebook.FamilyEtymology:
		if _, err := reader.ReadEtymologyNotebook(id); err != nil {
			return fmt.Errorf("read etymology %q: %w", id, err)
		}
	case notebook.FamilyGrammars:
		// Corrections attach to a story by entry title; parsing is the check.
	default:
		if _, ok := reader.GetEtymologyIndexes()[id]; ok {
			_, err = reader.ReadEtymologyNotebook(id)
		} else {
			_, err = reader.ReadFlashcardNotebooks(id)
		}
		if err != nil {
			return fmt.Errorf("read flashcards %q: %w", id, err)
		}
	}
	return nil
}

// printSourceWarnings prints the bundle's source warnings (an unused source, a
// ref its source can't link); errors already failed validateBundleLocally.
func printSourceWarnings(w io.Writer, files []bundleFile, meta bundleMeta) {
	issues, err := notebook.CheckBundleSources(meta.ID, bundleNotebookFiles(files, meta))
	if err != nil {
		return
	}
	for _, issue := range issues {
		if issue.Warning {
			_, _ = fmt.Fprintf(w, "warning: %s\n", issue.Message)
		}
	}
}

// bundleNotebookFiles converts a single-family bundle's files into the parser's
// input, under the family its kind names.
func bundleNotebookFiles(files []bundleFile, meta bundleMeta) []notebook.NotebookFile {
	family := notebook.FamilyForKind(meta.Kind)
	out := make([]notebook.NotebookFile, 0, len(files))
	for _, f := range files {
		if meta.Kind == compositeBundleKind {
			// A composite file names its own family and carries it as a path prefix.
			out = append(out, notebook.NotebookFile{Family: f.Family, Path: strings.TrimPrefix(f.RelPath, f.Family+"/"), Content: f.Content})
			continue
		}
		out = append(out, notebook.NotebookFile{Family: family, Path: f.RelPath, Content: f.Content})
	}
	return out
}

// newNotebookClient builds a bearer-authenticated NotebookService client for a
// server, reusing the shared credential store + BearerInterceptor (#80).
func newNotebookClient(store *CredentialStore, server string) apiv1connect.NotebookServiceClient {
	httpClient := &http.Client{Timeout: 120 * time.Second}
	return apiv1connect.NewNotebookServiceClient(
		httpClient,
		strings.TrimRight(server, "/"),
		connect.WithInterceptors(NewBearerInterceptor(store, server)),
	)
}

// NewNotebooksCommand builds `langner notebooks` (push / pull / list).
func NewNotebooksCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "notebooks",
		Short: "Manage your own notebooks on a langner server (push / pull / list / set-visibility / transfer)",
	}
	cmd.AddCommand(newNotebooksPushCommand(), newNotebooksPullCommand(), newNotebooksListCommand(), newNotebooksDeleteCommand(),
		newNotebooksSetVisibilityCommand(), newNotebooksTransferCommand(), newNotebooksTransfersCommand(),
		newNotebooksRespondCommand(true), newNotebooksRespondCommand(false), newNotebooksCancelTransferCommand())
	return cmd
}

func newNotebooksDeleteCommand() *cobra.Command {
	var server string
	cmd := &cobra.Command{
		Use:   "delete <nb_id>",
		Short: "Delete one of your notebooks on a server",
		Long: `Delete a notebook you own, by its id.

Find the id with 'langner notebooks list' (the NOTEBOOK ID column). This removes
the notebook's stored content and ownership; it cannot be undone.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := LoadCredentials()
			if err != nil {
				return err
			}
			target := store.ResolveServer(server)
			client := newNotebookClient(store, target)
			resp, err := client.DeleteNotebook(cmd.Context(), connect.NewRequest(&apiv1.DeleteNotebookRequest{
				NotebookId: args[0],
			}))
			if err != nil {
				return fmt.Errorf("delete notebook: %w", err)
			}
			fmt.Printf("Deleted notebook %s\n", resp.Msg.NotebookId)
			return nil
		},
	}
	cmd.Flags().StringVar(&server, "server", "", "server base URL")
	return cmd
}

// compositeLayoutHint shows the folder a composite notebook is pushed from,
// for a push refused because it omits some of the notebook's families.
const compositeLayoutHint = `A notebook with several families is pushed from one folder holding each family:
  <dir>/definitions/index.yml (+ the files it lists)
  <dir>/etymology/index.yml   (+ the files it lists)
Every family's index.yml declares the same id:. Family folders may be symlinks.`

func newNotebooksSetVisibilityCommand() *cobra.Command {
	var server string
	cmd := &cobra.Command{
		Use:   "set-visibility <nb_id> public|private",
		Short: "Make one of your notebooks public or private",
		Long: `Make a notebook you own public (every signed-in user can read and quiz it)
or private (only you). You stay its owner either way and can keep pushing
updates; later pushes keep the visibility. Other users see a public notebook's
content and its sources and license, never your learning history.

Find the id with 'langner notebooks list' (the NOTEBOOK ID column).`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			visibility := strings.ToLower(strings.TrimSpace(args[1]))
			if visibility != notebook.VisibilityPublic && visibility != notebook.VisibilityPrivate {
				return fmt.Errorf("visibility must be %q or %q, got %q", notebook.VisibilityPublic, notebook.VisibilityPrivate, args[1])
			}
			store, err := LoadCredentials()
			if err != nil {
				return err
			}
			client := newNotebookClient(store, store.ResolveServer(server))
			resp, err := client.SetNotebookVisibility(cmd.Context(), connect.NewRequest(&apiv1.SetNotebookVisibilityRequest{
				NotebookId: args[0],
				Visibility: visibility,
			}))
			if err != nil {
				return fmt.Errorf("set visibility: %w", err)
			}
			fmt.Printf("Notebook %s is now %s\n", resp.Msg.NotebookId, resp.Msg.Visibility)
			return nil
		},
	}
	cmd.Flags().StringVar(&server, "server", "", "server base URL")
	return cmd
}

func newNotebooksPushCommand() *cobra.Command {
	var server, notebookID, visibility string
	var replaceFamilies, forceID bool
	cmd := &cobra.Command{
		Use:   "push <dir|index.yml>",
		Short: "Validate and upload a notebook bundle (private by default)",
		Long: `Validate and upload a notebook bundle, private by default (--visibility public
makes it visible to every signed-in user; see also 'set-visibility').

Point at a single-family notebook dir (containing index.yml), or at a COMPOSITE
notebook: a parent dir whose subdirs are family buckets (definitions/, etymology/,
stories/, …) that share the same id: — the same on-disk shape a composite notebook
uses in the catalog. All families upload as ONE notebook under one server-minted id.

Updating a notebook replaces its content with the bundle. A bundle that leaves
out a family the notebook has (e.g. only etymology/ of a definitions +
etymology notebook) is refused; pass --replace-families to drop that family on
purpose. With --id, a bundle whose index.yml declares another notebook of yours
is refused; pass --force-id to store it under --id anyway.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			visibility = strings.ToLower(strings.TrimSpace(visibility))
			if visibility != "" && visibility != notebook.VisibilityPublic && visibility != notebook.VisibilityPrivate {
				return fmt.Errorf("--visibility must be %q or %q", notebook.VisibilityPublic, notebook.VisibilityPrivate)
			}
			files, meta, err := resolveNotebookBundle(args[0])
			if err != nil {
				return err
			}
			// Fail fast: validate locally before touching the server. A composite
			// bundle is already validated per-family inside resolveCompositeBundle.
			if meta.Kind != compositeBundleKind {
				if err := validateBundleLocally(files, meta); err != nil {
					return fmt.Errorf("bundle validation failed: %w", err)
				}
				printSourceWarnings(cmd.ErrOrStderr(), files, meta)
			}

			store, err := LoadCredentials()
			if err != nil {
				return err
			}
			target := store.ResolveServer(server)
			client := newNotebookClient(store, target)

			protoFiles := make([]*apiv1.NotebookFile, 0, len(files))
			for _, f := range files {
				protoFiles = append(protoFiles, &apiv1.NotebookFile{Path: f.RelPath, Content: f.Content})
			}
			resp, err := client.PushNotebook(cmd.Context(), connect.NewRequest(&apiv1.PushNotebookRequest{
				NotebookId:      notebookID,
				Kind:            meta.Kind,
				Name:            meta.Name,
				Files:           protoFiles,
				ContentHash:     bundleContentHash(files),
				ReplaceFamilies: replaceFamilies,
				ForceId:         forceID,
				Visibility:      visibility,
			}))
			if err != nil {
				if strings.Contains(err.Error(), string(apperr.PushFamiliesMissing)) {
					return fmt.Errorf("push notebook: %w\n\n%s", err, compositeLayoutHint)
				}
				return fmt.Errorf("push notebook: %w", err)
			}
			printPushResult(cmd.OutOrStdout(), resp.Msg)
			return nil
		},
	}
	cmd.Flags().StringVar(&server, "server", "", "server base URL")
	cmd.Flags().StringVar(&notebookID, "id", "", "existing nb_ id to update (default: create a new notebook)")
	cmd.Flags().BoolVar(&replaceFamilies, "replace-families", false, "drop the notebook's families this bundle leaves out")
	cmd.Flags().BoolVar(&forceID, "force-id", false, "push into --id even when the bundle declares another notebook of yours")
	cmd.Flags().StringVar(&visibility, "visibility", "", "public or private (default: private for a new notebook; an updated one keeps its visibility)")
	return cmd
}

// printPushResult prints what a push did: whether it created, updated or left
// the notebook unchanged, how an existing notebook was matched, what changed
// per kind, and how many new vocabulary notes it created.
func printPushResult(w io.Writer, r *apiv1.PushNotebookResponse) {
	notes := r.ImportedRows["notes"]
	switch r.Action {
	case apiv1.PushAction_PUSH_ACTION_UNCHANGED:
		// Unchanged content is never rewritten, but stale word links are
		// still removed, so "nothing written" holds only without changes.
		if len(r.Changes) == 0 {
			_, _ = fmt.Fprintf(w, "Unchanged: %s already matches this bundle (nothing written)\n", r.NotebookId)
		} else {
			_, _ = fmt.Fprintf(w, "Unchanged: %s already matches this bundle (content not rewritten)\n", r.NotebookId)
		}
		printPushNotices(w, r.Notices)
		printPushChanges(w, r.Changes)
		if notes > 0 {
			_, _ = fmt.Fprintf(w, "  new vocabulary notes: %d\n", notes)
		}
		return
	case apiv1.PushAction_PUSH_ACTION_CREATED:
		_, _ = fmt.Fprintf(w, "Created notebook %s (new)\n", r.NotebookId)
		parts := make([]string, 0, len(r.Changes))
		for _, c := range r.Changes {
			parts = append(parts, fmt.Sprintf("%s: %d added", c.Kind, c.Added))
		}
		if len(parts) > 0 {
			_, _ = fmt.Fprintf(w, "  %s\n", strings.Join(parts, " · "))
		}
	case apiv1.PushAction_PUSH_ACTION_UPDATED:
		_, _ = fmt.Fprintf(w, "Updated notebook %s (matched by %s)\n", r.NotebookId, pushMatchLabel(r.MatchedBy))
		printPushNotices(w, r.Notices)
		printPushChanges(w, r.Changes)
		if len(r.Changes) == 0 {
			_, _ = fmt.Fprintln(w, "  no file or item changed")
		}
	default: // a server that predates the push report
		_, _ = fmt.Fprintf(w, "Pushed notebook %s\n", r.NotebookId)
	}
	_, _ = fmt.Fprintf(w, "  new vocabulary notes: %d\n", notes)
}

// printPushNotices prints the server's notes about a push (which id check
// applied, a replaced display name).
func printPushNotices(w io.Writer, notices []string) {
	for _, n := range notices {
		_, _ = fmt.Fprintf(w, "  note: %s\n", n)
	}
}

// printPushChanges prints one aligned line per kind of change.
func printPushChanges(w io.Writer, changes []*apiv1.PushChange) {
	width := 0
	for _, c := range changes {
		width = max(width, len(c.Kind)+1)
	}
	for _, c := range changes {
		_, _ = fmt.Fprintf(w, "  %-*s %s\n", width, c.Kind+":", pushChangeSummary(c))
	}
}

// pushMatchLabel names how a push matched the notebook it updated.
func pushMatchLabel(m apiv1.PushMatch) string {
	switch m {
	case apiv1.PushMatch_PUSH_MATCH_EXPLICIT_ID:
		return "--id"
	case apiv1.PushMatch_PUSH_MATCH_DECLARED_ID:
		return "declared id"
	case apiv1.PushMatch_PUSH_MATCH_DISPLAY_NAME:
		return "display name"
	}
	return "unknown"
}

// pushChangeSummary describes one kind's changes, e.g. "2 changed (glorbare,
// vexare), 1 added (plumere), 0 removed". Files, families and links list only
// their non-zero counts, and files no names.
func pushChangeSummary(c *apiv1.PushChange) string {
	sparse := c.Kind == notebook.DiffKindFiles || c.Kind == notebook.DiffKindFamilies || c.Kind == notebook.DiffKindLinks
	buckets := []struct {
		label   string
		n       int32
		samples []string
	}{
		{"changed", c.Changed, c.ChangedSamples},
		{"added", c.Added, c.AddedSamples},
		{"removed", c.Removed, c.RemovedSamples},
	}
	parts := make([]string, 0, len(buckets))
	for _, b := range buckets {
		if sparse && b.n == 0 {
			continue
		}
		part := fmt.Sprintf("%d %s", b.n, b.label)
		if c.Kind != notebook.DiffKindFiles && len(b.samples) > 0 {
			names := strings.Join(b.samples, ", ")
			if int(b.n) > len(b.samples) {
				names += ", …"
			}
			part += " (" + names + ")"
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, ", ")
}

func newNotebooksPullCommand() *cobra.Command {
	var server, outDir string
	cmd := &cobra.Command{
		Use:   "pull <nb_id>",
		Short: "Download a notebook's files to a directory",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := LoadCredentials()
			if err != nil {
				return err
			}
			target := store.ResolveServer(server)
			client := newNotebookClient(store, target)
			resp, err := client.PullNotebook(cmd.Context(), connect.NewRequest(&apiv1.PullNotebookRequest{
				NotebookId: args[0],
			}))
			if err != nil {
				return fmt.Errorf("pull notebook: %w", err)
			}
			dest := outDir
			if dest == "" {
				dest = args[0]
			}
			for _, f := range resp.Msg.Files {
				p := filepath.Join(dest, filepath.Clean("/"+f.Path))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					return fmt.Errorf("mkdir %s: %w", p, err)
				}
				if err := os.WriteFile(p, f.Content, 0o644); err != nil {
					return fmt.Errorf("write %s: %w", p, err)
				}
			}
			fmt.Printf("Pulled %d file(s) to %s\n", len(resp.Msg.Files), dest)
			return nil
		},
	}
	cmd.Flags().StringVar(&server, "server", "", "server base URL")
	cmd.Flags().StringVar(&outDir, "out", "", "output directory (default: the notebook id)")
	return cmd
}

func newNotebooksListCommand() *cobra.Command {
	var server string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List your own notebooks on a server",
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := LoadCredentials()
			if err != nil {
				return err
			}
			target := store.ResolveServer(server)
			client := newNotebookClient(store, target)
			resp, err := client.ListMyNotebooks(cmd.Context(), connect.NewRequest(&apiv1.ListMyNotebooksRequest{}))
			if err != nil {
				return fmt.Errorf("list notebooks: %w", err)
			}
			if len(resp.Msg.Notebooks) == 0 {
				fmt.Println("No notebooks yet. Push one with `langner notebooks push <dir>`.")
				return nil
			}
			entries := resp.Msg.Notebooks
			sort.Slice(entries, func(i, j int) bool { return entries[i].NotebookId < entries[j].NotebookId })
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "NOTEBOOK ID\tVISIBILITY\tNAME")
			for _, e := range entries {
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", e.NotebookId, e.Visibility, e.Name)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().StringVar(&server, "server", "", "server base URL")
	return cmd
}

// bundleContentHash mirrors notebook.HashBundle for the client-side hash the
// server re-verifies.
func bundleContentHash(files []bundleFile) string {
	nbFiles := make([]notebook.NotebookFile, 0, len(files))
	for _, f := range files {
		nbFiles = append(nbFiles, notebook.NotebookFile{Path: f.RelPath, Content: f.Content})
	}
	return notebook.HashBundle(nbFiles)
}
