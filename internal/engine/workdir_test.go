package engine

import (
	"os"
	"path/filepath"
	"testing"

	"hyprflow/internal/adapter"
	"hyprflow/internal/store"
)

func TestCreateWorkflowUsesConfiguredDefaultWorkdir(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "state.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cfg := adapter.DefaultConfig()
	cfg.DefaultWorkdir = "~/proj/remote-default"
	eng := New(Config{
		Store:    st,
		Adapters: cfg,
		StateDir: tmp,
	})

	home, _ := os.UserHomeDir()
	wantDefault := filepath.Join(home, "proj", "remote-default")

	wf1, err := eng.CreateWorkflow("wf-default", "")
	if err != nil {
		t.Fatalf("create default workflow: %v", err)
	}
	if wf1.Workdir != wantDefault {
		t.Fatalf("expected workflow workdir %q, got %q", wantDefault, wf1.Workdir)
	}

	wf2, err := eng.CreateWorkflow("wf-explicit", "/custom/explicit")
	if err != nil {
		t.Fatalf("create explicit workflow: %v", err)
	}
	if wf2.Workdir != "/custom/explicit" {
		t.Fatalf("expected explicit workdir %q, got %q", "/custom/explicit", wf2.Workdir)
	}

	ping := eng.Ping()
	if got, _ := ping["default_workdir"].(string); got != wantDefault {
		t.Fatalf("expected ping default_workdir %q, got %q", wantDefault, got)
	}
}
