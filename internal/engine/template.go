package engine

import (
	"fmt"

	"gopkg.in/yaml.v3"
	"hyprflow/internal/id"
	"hyprflow/internal/store"
)

type TemplateSpec struct {
	Name  string             `yaml:"name"`
	Nodes []TemplateNodeSpec `yaml:"nodes"`
	Edges []TemplateEdgeSpec `yaml:"edges"`
}

type TemplateNodeSpec struct {
	Key               string   `yaml:"key"`
	DisplayName       string   `yaml:"display_name"`
	Kind              string   `yaml:"kind"` // worker | gate
	Adapter           string   `yaml:"adapter"`
	Host              string   `yaml:"host"`
	Workdir           string   `yaml:"workdir"`
	ContextMode       string   `yaml:"context_mode"`
	Locks             []string `yaml:"locks"`
	ExpectedArtifacts []string `yaml:"expected_artifacts"`
	Instruction       string   `yaml:"instruction"`
	TimeoutSec        int      `yaml:"timeout_sec"`
	NotifyMaster      bool     `yaml:"notify_master"`
}

type TemplateEdgeSpec struct {
	From      string `yaml:"from"`
	To        string `yaml:"to"`
	Condition string `yaml:"condition"`
	MaxLoops  int    `yaml:"max_loops"`
}

// LoadTemplate parses a YAML workflow template and instantiates it into SQLite.
func (e *Engine) LoadTemplate(yamlBytes []byte, workdir, displayNameOverride string) (store.Workflow, error) {
	var tpl TemplateSpec
	if err := yaml.Unmarshal(yamlBytes, &tpl); err != nil {
		return store.Workflow{}, fmt.Errorf("parse template yaml: %w", err)
	}
	name := tpl.Name
	if displayNameOverride != "" {
		name = displayNameOverride
	}
	if name == "" {
		name = "untitled-workflow"
	}

	wf, err := e.CreateWorkflow(name, workdir)
	if err != nil {
		return store.Workflow{}, err
	}

	keyToID := make(map[string]string, len(tpl.Nodes))
	for _, n := range tpl.Nodes {
		if n.Key == "" {
			return store.Workflow{}, fmt.Errorf("template node missing key")
		}
		tkID := id.New("tk")
		keyToID[n.Key] = tkID
		kind := n.Kind
		if kind == "" {
			kind = "worker"
		}
		dn := n.DisplayName
		if dn == "" {
			dn = n.Key
		}
		_, err := e.UpsertTask(store.Task{
			ID:                tkID,
			WfID:              wf.ID,
			DisplayName:       dn,
			Kind:              kind,
			Adapter:           n.Adapter,
			Host:              n.Host,
			Workdir:           n.Workdir,
			ContextMode:       n.ContextMode,
			Locks:             n.Locks,
			ExpectedArtifacts: n.ExpectedArtifacts,
			Instruction:       n.Instruction,
			TimeoutSec:        n.TimeoutSec,
			NotifyMaster:      n.NotifyMaster,
		})
		if err != nil {
			return store.Workflow{}, err
		}
	}

	for _, ed := range tpl.Edges {
		fromID, ok1 := keyToID[ed.From]
		toID, ok2 := keyToID[ed.To]
		if !ok1 || !ok2 {
			return store.Workflow{}, fmt.Errorf("template edge references unknown key (%q -> %q)", ed.From, ed.To)
		}
		if err := e.LinkTasks(wf.ID, fromID, toID, ed.Condition, ed.MaxLoops); err != nil {
			return store.Workflow{}, err
		}
	}

	return wf, nil
}
