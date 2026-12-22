package adapter

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

type Profile struct {
	Mode          string            `toml:"mode"`           // oneshot | interactive
	CmdMaster     []string          `toml:"cmd_master"`     // optional dedicated interactive master launch (falls back to cmd_fresh)
	CmdFresh      []string          `toml:"cmd_fresh"`      // default interactive / fresh launch
	CmdOneshot    []string          `toml:"cmd_oneshot"`    // non-interactive single run
	CmdResume     []string          `toml:"cmd_resume"`     // resume existing session_id
	ReportChannel string            `toml:"report_channel"` // mcp | cli | cli_or_file
	Env           map[string]string `toml:"env"`
	RequiredEnv   []string          `toml:"required_env"` // optional env vars required before worker dispatch
}

type Config struct {
	DefaultMaster  string             `toml:"default_master"`
	DefaultWorkdir string             `toml:"default_workdir"`
	Adapters       map[string]Profile `toml:"adapters"`
}

func DefaultConfig() *Config {
	return &Config{
		DefaultMaster: "claude",
		Adapters: map[string]Profile{
			"claude": {
				Mode:          "interactive",
				CmdFresh:      []string{"claude", "--mcp-config", "{{mcp_config}}"},
				CmdOneshot:    []string{"claude", "-p", "{{prompt_brief}}", "--mcp-config", "{{mcp_config}}"},
				CmdResume:     []string{"claude", "--resume", "{{session_id}}", "-p", "{{prompt_brief}}", "--mcp-config", "{{mcp_config}}"},
				ReportChannel: "mcp",
			},
			"qoder": {
				Mode:          "interactive",
				CmdFresh:      []string{"qodercli", "--workdir", "{{workdir}}"},
				CmdOneshot:    []string{"qodercli", "--workdir", "{{workdir}}", "-p", "{{prompt_brief}}"},
				ReportChannel: "cli_or_file",
			},
			"agy": {
				Mode:          "oneshot",
				CmdFresh:      []string{"agy", "run", "--prompt-file", "{{prompt_file}}"},
				CmdOneshot:    []string{"agy", "run", "--prompt-file", "{{prompt_file}}"},
				ReportChannel: "cli_or_file",
			},
			"mock": {
				Mode: "oneshot",
				CmdFresh: []string{
					"sh", "-c",
					"echo '[MOCK] task='$FLOW_TASK_ID' run='$FLOW_RUN_ID; sleep 1; mkdir -p \"$FLOW_ARTIFACT_DIR\"; echo '# Mock Result' > \"$FLOW_ARTIFACT_DIR/output.md\"; flow report --sock \"$FLOW_CALLBACK_SOCK\" --run \"$FLOW_RUN_ID\" --token \"$FLOW_ATTEMPT_TOKEN\" --status done --verdict pass --summary 'Mock run completed' --artifact output=\"$FLOW_ARTIFACT_DIR/output.md\"",
				},
				CmdOneshot: []string{
					"sh", "-c",
					"echo '[MOCK] task='$FLOW_TASK_ID' run='$FLOW_RUN_ID; sleep 1; mkdir -p \"$FLOW_ARTIFACT_DIR\"; echo '# Mock Result' > \"$FLOW_ARTIFACT_DIR/output.md\"; flow report --sock \"$FLOW_CALLBACK_SOCK\" --run \"$FLOW_RUN_ID\" --token \"$FLOW_ATTEMPT_TOKEN\" --status done --verdict pass --summary 'Mock run completed' --artifact output=\"$FLOW_ARTIFACT_DIR/output.md\"",
				},
				ReportChannel: "cli",
			},
			"shell": {
				Mode:          "interactive",
				CmdFresh:      []string{"bash", "-l"},
				ReportChannel: "cli",
			},
		},
	}
}

func LoadConfig(path string) (*Config, error) {
	cfg := DefaultConfig()
	if path == "" {
		home, _ := os.UserHomeDir()
		path = filepath.Join(home, ".config", "flow", "adapters.toml")
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return cfg, nil
	}
	var userCfg Config
	if _, err := toml.DecodeFile(path, &userCfg); err != nil {
		return nil, fmt.Errorf("parse adapters.toml %s: %w", path, err)
	}
	if userCfg.DefaultMaster != "" {
		cfg.DefaultMaster = userCfg.DefaultMaster
	}
	if strings.TrimSpace(userCfg.DefaultWorkdir) != "" {
		cfg.DefaultWorkdir = strings.TrimSpace(userCfg.DefaultWorkdir)
	}
	for k, v := range userCfg.Adapters {
		cfg.Adapters[k] = v
	}
	return cfg, nil
}

// ExpandHome expands a leading "~" or "~/" using the current host's home directory.
func ExpandHome(path string) string {
	p := strings.TrimSpace(path)
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, strings.TrimPrefix(p, "~/"))
		}
	}
	return p
}

// EffectiveDefaultWorkdir returns the configured default_workdir (with "~/" expanded),
// falling back to the daemon process working directory when unset.
func (c *Config) EffectiveDefaultWorkdir() string {
	if c != nil && strings.TrimSpace(c.DefaultWorkdir) != "" {
		return ExpandHome(c.DefaultWorkdir)
	}
	wd, _ := os.Getwd()
	return wd
}

func (c *Config) Get(name string) (Profile, error) {
	if name == "" {
		name = c.DefaultMaster
	}
	p, ok := c.Adapters[name]
	if !ok {
		return Profile{}, fmt.Errorf("unknown adapter %q (configure in ~/.config/flow/adapters.toml)", name)
	}
	return p, nil
}

func expandTemplate(tpl []string, vars map[string]string) []string {
	out := make([]string, len(tpl))
	for i, arg := range tpl {
		s := arg
		for k, v := range vars {
			s = strings.ReplaceAll(s, "{{"+k+"}}", v)
		}
		out[i] = s
	}
	return out
}

// RenderMasterCommand selects cmd_master if configured, falling back to cmd_fresh for interactive Master launch.
func RenderMasterCommand(p Profile, vars map[string]string) ([]string, error) {
	var tpl []string
	switch {
	case len(p.CmdMaster) > 0:
		tpl = p.CmdMaster
	case len(p.CmdFresh) > 0:
		tpl = p.CmdFresh
	default:
		return nil, fmt.Errorf("adapter profile has no cmd_master or cmd_fresh template configured")
	}
	return expandTemplate(tpl, vars), nil
}

// ValidateRequiredEnv ensures all env vars declared in profile.RequiredEnv are set in profile.Env or the host environment.
func ValidateRequiredEnv(p Profile) error {
	var missing []string
	for _, key := range p.RequiredEnv {
		k := strings.TrimSpace(key)
		if k == "" {
			continue
		}
		if strings.TrimSpace(p.Env[k]) != "" || strings.TrimSpace(os.Getenv(k)) != "" {
			continue
		}
		missing = append(missing, k)
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required environment variable(s): %s", strings.Join(missing, ", "))
	}
	return nil
}

// RenderCommand selects the right command template based on mode & context strategy and replaces placeholders.
func RenderCommand(p Profile, contextMode, sessionID string, vars map[string]string) ([]string, error) {
	var tpl []string
	switch {
	case contextMode == "resume" && sessionID != "" && len(p.CmdResume) > 0:
		tpl = p.CmdResume
	case p.Mode == "oneshot" && len(p.CmdOneshot) > 0:
		tpl = p.CmdOneshot
	case len(p.CmdFresh) > 0:
		tpl = p.CmdFresh
	default:
		return nil, fmt.Errorf("adapter profile has no command template configured")
	}

	return expandTemplate(tpl, vars), nil
}
