package adapter

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigDefaultWorkdir(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "adapters.toml")
	content := `default_master = "claude"
default_workdir = "~/work/demo"
`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	home, _ := os.UserHomeDir()
	want := filepath.Join(home, "work", "demo")
	if got := cfg.EffectiveDefaultWorkdir(); got != want {
		t.Fatalf("expected default workdir %q, got %q", want, got)
	}
}

func TestEffectiveDefaultWorkdirFallbackToCwd(t *testing.T) {
	cfg := DefaultConfig()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if got := cfg.EffectiveDefaultWorkdir(); got != cwd {
		t.Fatalf("expected fallback cwd %q, got %q", cwd, got)
	}
}

func TestRenderMasterCommandAndRequiredEnv(t *testing.T) {
	prof := Profile{
		Mode:        "interactive",
		CmdMaster:   []string{"agy", "-i", "master {{wf_id}}"},
		CmdFresh:    []string{"agy", "-i", "{{prompt_brief}}"},
		RequiredEnv: []string{"HYPRFLOW_TEST_REQ_ENV"},
		Env:         map[string]string{},
	}
	masterCmd, err := RenderMasterCommand(prof, map[string]string{"wf_id": "wf_1"})
	if err != nil {
		t.Fatalf("RenderMasterCommand: %v", err)
	}
	if len(masterCmd) != 3 || masterCmd[2] != "master wf_1" {
		t.Fatalf("unexpected master cmd: %v", masterCmd)
	}
	workerCmd, err := RenderCommand(prof, "fresh", "", map[string]string{"prompt_brief": "do task"})
	if err != nil {
		t.Fatalf("RenderCommand: %v", err)
	}
	if len(workerCmd) != 3 || workerCmd[2] != "do task" {
		t.Fatalf("unexpected worker cmd: %v", workerCmd)
	}
	if err := ValidateRequiredEnv(prof); err == nil {
		t.Fatal("expected ValidateRequiredEnv to fail when env is unset")
	}
	prof.Env["HYPRFLOW_TEST_REQ_ENV"] = "ok"
	if err := ValidateRequiredEnv(prof); err != nil {
		t.Fatalf("expected ValidateRequiredEnv to pass when set in profile.Env: %v", err)
	}
}
