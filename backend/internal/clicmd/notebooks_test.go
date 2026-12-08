package clicmd

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
)

func TestPrintPushResult(t *testing.T) {
	tests := []struct {
		name   string
		resp   *apiv1.PushNotebookResponse
		golden string
		want   string
	}{
		{
			name: "updated",
			resp: &apiv1.PushNotebookResponse{
				NotebookId:   "my-roots",
				ImportedRows: map[string]int32{"notes": 0},
				Action:       apiv1.PushAction_PUSH_ACTION_UPDATED,
				MatchedBy:    apiv1.PushMatch_PUSH_MATCH_EXPLICIT_ID,
				Changes: []*apiv1.PushChange{
					{Kind: "files", Changed: 3, ChangedSamples: []string{"etymology/a.yml", "etymology/b.yml", "etymology/c.yml"}},
					{Kind: "origins", Changed: 12, ChangedSamples: []string{"glorbare", "vexare"}},
				},
			},
			golden: "push_updated.golden",
		},
		{
			name: "unchanged",
			resp: &apiv1.PushNotebookResponse{
				NotebookId:   "my-roots",
				ImportedRows: map[string]int32{"notes": 0},
				Action:       apiv1.PushAction_PUSH_ACTION_UNCHANGED,
				MatchedBy:    apiv1.PushMatch_PUSH_MATCH_EXPLICIT_ID,
			},
			golden: "push_unchanged.golden",
		},
		{
			name: "created",
			resp: &apiv1.PushNotebookResponse{
				NotebookId:   "nb_xxxxx",
				ImportedRows: map[string]int32{"notes": 20},
				Action:       apiv1.PushAction_PUSH_ACTION_CREATED,
				Changes: []*apiv1.PushChange{
					{Kind: "files", Added: 4},
					{Kind: "definitions", Added: 20},
				},
			},
			golden: "push_created.golden",
		},
		{
			name: "updated by display name with items added and removed",
			resp: &apiv1.PushNotebookResponse{
				NotebookId:   "nb_xxxxx",
				ImportedRows: map[string]int32{"notes": 1},
				Action:       apiv1.PushAction_PUSH_ACTION_UPDATED,
				MatchedBy:    apiv1.PushMatch_PUSH_MATCH_DISPLAY_NAME,
				Changes: []*apiv1.PushChange{
					{Kind: "files", Changed: 1, Added: 1},
					{Kind: "definitions", Added: 1, AddedSamples: []string{"glorbid"}},
					{Kind: "origins", Added: 1, Removed: 1, AddedSamples: []string{"plumere"}, RemovedSamples: []string{"trundare"}},
				},
			},
			want: `Updated notebook nb_xxxxx (matched by display name)
  files:       1 changed, 1 added
  definitions: 0 changed, 1 added (glorbid), 0 removed
  origins:     0 changed, 1 added (plumere), 1 removed (trundare)
  new vocabulary notes: 1
`,
		},
		{
			name: "unchanged with notes recreated",
			resp: &apiv1.PushNotebookResponse{
				NotebookId:   "my-roots",
				ImportedRows: map[string]int32{"notes": 2},
				Action:       apiv1.PushAction_PUSH_ACTION_UNCHANGED,
				MatchedBy:    apiv1.PushMatch_PUSH_MATCH_DECLARED_ID,
			},
			want: "Unchanged: my-roots already matches this bundle (nothing written)\n  new vocabulary notes: 2\n",
		},
		{
			name: "updated with families dropped, links removed and notices",
			resp: &apiv1.PushNotebookResponse{
				NotebookId:   "course-a",
				ImportedRows: map[string]int32{"notes": 0},
				Action:       apiv1.PushAction_PUSH_ACTION_UPDATED,
				MatchedBy:    apiv1.PushMatch_PUSH_MATCH_EXPLICIT_ID,
				Notices: []string{
					`--force-id: pushed into "course-a" although the bundle declares your notebook "course-b" ("Course B")`,
					`display name "Course B" replaces the stored name "Course A"`,
				},
				Changes: []*apiv1.PushChange{
					{Kind: "families", Removed: 1, RemovedSamples: []string{"definitions"}},
					{Kind: "files", Removed: 2, RemovedSamples: []string{"definitions/index.yml", "definitions/unit1.yml"}},
					{Kind: "definitions", Removed: 3, RemovedSamples: []string{"glorbid", "glorbent", "vexatory"}},
					{Kind: "links", Removed: 7, RemovedSamples: []string{"glorbid", "glorbent", "vexatory", "plumic", "trundle"}},
				},
			},
			golden: "push_replaced.golden",
		},
		{
			name: "unchanged with stale links removed",
			resp: &apiv1.PushNotebookResponse{
				NotebookId:   "course-a",
				ImportedRows: map[string]int32{"notes": 0},
				Action:       apiv1.PushAction_PUSH_ACTION_UNCHANGED,
				MatchedBy:    apiv1.PushMatch_PUSH_MATCH_EXPLICIT_ID,
				Changes:      []*apiv1.PushChange{{Kind: "links", Removed: 2, RemovedSamples: []string{"plumic", "trundle"}}},
			},
			golden: "push_unchanged_links.golden",
		},
		{
			name: "server without a push report",
			resp: &apiv1.PushNotebookResponse{
				NotebookId:   "nb_xxxxx",
				ImportedRows: map[string]int32{"notes": 3},
			},
			want: "Pushed notebook nb_xxxxx\n  new vocabulary notes: 3\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := tt.want
			if tt.golden != "" {
				data, err := os.ReadFile(filepath.Join("testdata", tt.golden))
				require.NoError(t, err)
				want = string(data)
			}
			var got bytes.Buffer
			printPushResult(&got, tt.resp)
			assert.Equal(t, want, got.String())
		})
	}
}
