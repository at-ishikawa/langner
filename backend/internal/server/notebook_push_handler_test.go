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
