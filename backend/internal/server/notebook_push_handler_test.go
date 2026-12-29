package server

import (
	"testing"

	"github.com/stretchr/testify/assert"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/notebook"
)

func TestPushChanges(t *testing.T) {
	tests := []struct {
		name    string
		changes []notebook.ContentChange
		want    []*apiv1.PushChange
	}{
		{
			name: "no changes",
			want: []*apiv1.PushChange{},
		},
		{
			name: "samples are capped, counts are exact",
			changes: []notebook.ContentChange{{
				Kind:    "origins",
				Added:   []string{"a1"},
				Changed: []string{"c1", "c2", "c3", "c4", "c5", "c6", "c7"},
			}},
			want: []*apiv1.PushChange{{
				Kind:           "origins",
				Added:          1,
				Changed:        7,
				AddedSamples:   []string{"a1"},
				ChangedSamples: []string{"c1", "c2", "c3", "c4", "c5"},
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, pushChanges(tt.changes))
		})
	}
}

func TestMissingFamilies(t *testing.T) {
	content := func(families ...string) notebook.NotebookContent {
		nc := notebook.NotebookContent{ID: "course-a"}
		for _, f := range families {
			nc.Families = append(nc.Families, notebook.FamilyContent{Family: f})
		}
		return nc
	}
	tests := []struct {
		name           string
		stored, pushed notebook.NotebookContent
		want           []string
	}{
		{name: "new notebook", stored: content(), pushed: content("definitions"), want: nil},
		{name: "every family pushed", stored: content("etymology", "definitions"), pushed: content("definitions", "etymology"), want: nil},
		{name: "a family added", stored: content("definitions"), pushed: content("definitions", "etymology"), want: nil},
		{name: "one family left out", stored: content("definitions", "etymology"), pushed: content("etymology"), want: []string{"definitions"}},
		{name: "family swapped", stored: content("stories", "flashcards"), pushed: content("grammars"), want: []string{"flashcards", "stories"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, missingFamilies(tt.stored, tt.pushed))
		})
	}
}
