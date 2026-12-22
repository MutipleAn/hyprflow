package adapter

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"hyprflow/internal/store"
)

type PromptParams struct {
	RunDir         string
	Workflow       store.Workflow
	Task           store.Task
	RunID          string
	AttemptToken   string
	Instruction    string
	InputArtifacts []store.Artifact
	Decisions      []store.Decision
	CallbackSock   string
	ReportFile     string
	ArtifactDir    string
}

// WritePromptFile writes a self-contained prompt.md to avoid PTY paste truncation or quoting bugs.
func WritePromptFile(p PromptParams) (string, error) {
	if err := os.MkdirAll(p.RunDir, 0o755); err != nil {
		return "", err
	}
	if err := os.MkdirAll(p.ArtifactDir, 0o755); err != nil {
		return "", err
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# Task: %s (`%s`)\n\n", p.Task.DisplayName, p.Task.ID)
	fmt.Fprintf(&b, "- **Workflow**: %s (`%s`)\n", p.Workflow.DisplayName, p.Workflow.ID)
	fmt.Fprintf(&b, "- **Run ID**: `%s`\n", p.RunID)
	fmt.Fprintf(&b, "- **Context Mode**: `%s`\n", p.Task.ContextMode)
	fmt.Fprintf(&b, "- **Artifact Output Dir**: `%s`\n\n", p.ArtifactDir)

	b.WriteString("## Instruction\n\n")
	if strings.TrimSpace(p.Instruction) != "" {
		b.WriteString(p.Instruction + "\n\n")
	} else {
		b.WriteString(p.Task.Instruction + "\n\n")
	}

	if len(p.Decisions) > 0 {
		b.WriteString("## Active Workflow Decisions (Must Follow)\n\n")
		for _, d := range p.Decisions {
			fmt.Fprintf(&b, "- [#%d] %s\n", d.ID, d.Content)
		}
		b.WriteString("\n")
	}

	if len(p.InputArtifacts) > 0 {
		b.WriteString("## Input Artifacts (Read-Only)\n\n")
		for _, a := range p.InputArtifacts {
			fmt.Fprintf(&b, "- **%s** (v%d, from `%s`): `%s`\n", a.Role, a.Version, a.TaskID, a.Path)
		}
		b.WriteString("\n")
	}

	b.WriteString("## Completion Reporting Protocol (Level 1)\n\n")
	b.WriteString("When finished, report completion via ONE of the following:\n")
	b.WriteString("1. **MCP Tool (preferred)**: call `flow_report_result(status, verdict, summary, artifacts)`.\n")
	fmt.Fprintf(&b, "2. **CLI Command**:\n   ```bash\n   flow report --sock %s --run %s --token %s --status done --verdict pass --summary \"<brief summary>\" --artifact output=%s/<file>\n   ```\n",
		p.CallbackSock, p.RunID, p.AttemptToken, p.ArtifactDir)
	fmt.Fprintf(&b, "3. **Atomic JSON Fallback**: write `flow.report/v1` JSON to `%s.tmp` and `mv` to `%s`.\n", p.ReportFile, p.ReportFile)

	promptPath := filepath.Join(p.RunDir, "prompt.md")
	if err := os.WriteFile(promptPath, []byte(b.String()), 0o644); err != nil {
		return "", err
	}
	return promptPath, nil
}

// WriteDecisionsMarkdown syncs active decisions to .flow/workflows/<wf_id>/decisions.md for Master /clear recovery.
func WriteDecisionsMarkdown(wfDir string, decisions []store.Decision) error {
	if err := os.MkdirAll(wfDir, 0o755); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("# Workflow Decisions\n\n")
	for _, d := range decisions {
		fmt.Fprintf(&b, "- [#%d] %s\n", d.ID, d.Content)
	}
	return os.WriteFile(filepath.Join(wfDir, "decisions.md"), []byte(b.String()), 0o644)
}

// WriteMCPConfig generates a scoped stdio mcp_config.json pointing to `flow mcp`.
func WriteMCPConfig(destPath, flowBin, controlSock, role, wfID, runID, attemptToken string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	args := []string{"mcp", "--role", role, "--sock", controlSock}
	if role == "master" {
		args = append(args, "--wf", wfID)
	} else {
		args = append(args, "--run", runID, "--token", attemptToken)
	}
	cfg := map[string]any{
		"mcpServers": map[string]any{
			"flowd": map[string]any{
				"command": flowBin,
				"args":    args,
			},
		},
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(destPath, raw, 0o600)
}
