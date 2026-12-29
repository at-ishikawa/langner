package server

import (
	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// attributionToProto converts a resolved attribution; nil stays nil (the
// author's own writing).
func attributionToProto(a *notebook.Attribution) *apiv1.Attribution {
	if a == nil {
		return nil
	}
	return &apiv1.Attribution{SourceId: a.SourceID, Name: a.Name, License: a.License, Link: a.Link}
}

// fieldSourcesToProto resolves a note's or origin's `sources:` map.
func fieldSourcesToProto(resolver notebook.SourceResolver, refs map[string]string) map[string]*apiv1.Attribution {
	return resolvedFieldSourcesToProto(resolver.ResolveFields(refs))
}

// resolvedFieldSourcesToProto converts already-resolved field attributions.
func resolvedFieldSourcesToProto(resolved map[string]notebook.Attribution) map[string]*apiv1.Attribution {
	if len(resolved) == 0 {
		return nil
	}
	out := make(map[string]*apiv1.Attribution, len(resolved))
	for field, a := range resolved {
		out[field] = attributionToProto(&a)
	}
	return out
}

// exampleDetailsToProto converts examples with their highlight and resolved
// attribution, in order.
func exampleDetailsToProto(resolver notebook.SourceResolver, examples notebook.Examples) []*apiv1.NotebookExample {
	if len(examples) == 0 {
		return nil
	}
	out := make([]*apiv1.NotebookExample, len(examples))
	for i, ex := range examples {
		out[i] = &apiv1.NotebookExample{Text: ex.Text, Highlight: ex.Highlight, Source: attributionToProto(resolver.Resolve(ex.Source))}
	}
	return out
}

// notebookSourcesToProto converts a notebook's declared sources for the
// attribution footer. The per-item link template is internal: the footer
// links each source's own url.
func notebookSourcesToProto(sources []notebook.NotebookSource) []*apiv1.NotebookSource {
	if len(sources) == 0 {
		return nil
	}
	out := make([]*apiv1.NotebookSource, len(sources))
	for i, s := range sources {
		out[i] = &apiv1.NotebookSource{Id: s.ID, Name: s.Name, Url: s.URL, License: s.License, LicenseUrl: s.LicenseURL}
	}
	return out
}
