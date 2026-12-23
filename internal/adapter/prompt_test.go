package adapter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hyprflow/internal/store"
)

func TestWritePromptFileSingleChannel(t *testing.T) {
	cases := []struct {
		channel string
		want    string
		forbid  []string
	}{
		{
			channel: "mcp",
			want:    "flow_report_result",
			forbid:  []string{"flow report --sock", "report.json.tmp"},
		},
		{
			channel: "cli",
			want:    "flow report --sock",
			forbid:  []string{"flow_report_result", "report.json.tmp"},
		},
		{
			channel: "cli_or_file",
			want:    "flow report --sock",
			forbid:  []string{"flow_report_result", "report.json.tmp"},
		},
		{
			channel: "file",
			want:    "report.json.tmp",
			forbid:  []string{"flow_report_result", "flow report --sock"},
		},
	}

	for _, tc := range cases {
		dir := t.TempDir()
		p, err := WritePromptFile(PromptParams{
			RunDir:        filepath.Join(dir, "run"),
			ArtifactDir:   filepath.Join(dir, "art"),
			Workflow:      store.Workflow{ID: "wf_1", DisplayName: "demo"},
			Task:          store.Task{ID: "tk_1", DisplayName: "step", ContextMode: "fresh"},
			RunID:         "run_1",
			AttemptToken:  "tok_1",
			Instruction:   "do work",
			CallbackSock:  "/tmp/cb.sock",
			ReportFile:    filepath.Join(dir, "run", "report.json"),
			ReportChannel: tc.channel,
		})
		if err != nil {
			t.Fatalf("channel %q: %v", tc.channel, err)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read prompt: %v", err)
		}
		txt := string(raw)
		if !strings.Contains(txt, tc.want) {
			t.Errorf("channel %q: expected %q in prompt.md:\n%s", tc.channel, tc.want, txt)
		}
		for _, f := range tc.forbid {
			if strings.Contains(txt, f) {
				t.Errorf("channel %q: must not contain redundant %q in prompt.md", tc.channel, f)
			}
		}
	}
}
