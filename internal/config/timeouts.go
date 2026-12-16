package config

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"gopkg.in/yaml.v3"
)

type Timeouts struct {
	Run           time.Duration `yaml:"run"`
	ModelRequest  time.Duration `yaml:"model_request"`
	Startup       time.Duration `yaml:"startup"`
	Connect       time.Duration `yaml:"connect"`
	NativeRequest time.Duration `yaml:"native_request"`
	Send          time.Duration `yaml:"send"`
	Stop          time.Duration `yaml:"stop"`
	Shutdown      time.Duration `yaml:"shutdown"`
	Idle          time.Duration `yaml:"idle"`
}

func (t *Timeouts) defaults() error {
	for _, v := range []struct {
		p *time.Duration
		d time.Duration
	}{
		{&t.Run, domain.DefaultLongTaskTimeout}, {&t.ModelRequest, domain.DefaultLongTaskTimeout},
		{&t.Startup, 30 * time.Second}, {&t.Connect, 20 * time.Second}, {&t.NativeRequest, 30 * time.Second},
		{&t.Send, 30 * time.Second}, {&t.Stop, 30 * time.Second}, {&t.Shutdown, time.Minute}, {&t.Idle, 30 * time.Minute},
	} {
		if *v.p == 0 {
			*v.p = v.d
		}
		if *v.p < time.Millisecond {
			return fmt.Errorf("timeout must be positive")
		}
	}
	if t.Stop > time.Minute || t.Shutdown > time.Minute || t.Stop > t.Shutdown || t.Startup > 2*time.Minute {
		return fmt.Errorf("control timeout exceeds shutdown/startup budget")
	}
	return nil
}

func (t Timeouts) Values() map[string]string {
	return map[string]string{"run": t.Run.String(), "model_request": t.ModelRequest.String(), "startup": t.Startup.String(), "connect": t.Connect.String(), "native_request": t.NativeRequest.String(), "send": t.Send.String(), "stop": t.Stop.String(), "shutdown": t.Shutdown.String(), "idle": t.Idle.String()}
}

// SetLongTimeouts edits only the two long task budgets, preserving other YAML nodes.
func SetLongTimeouts(path, env string, run, model *time.Duration) (Timeouts, error) {
	c, err := Load(path, env)
	if err != nil {
		return Timeouts{}, err
	}
	if run == nil && model == nil {
		return Timeouts{}, fmt.Errorf("at least one timeout is required")
	}
	if run != nil {
		if *run < time.Millisecond {
			return Timeouts{}, fmt.Errorf("run timeout must be positive")
		}
		c.Timeouts.Run = *run
	}
	if model != nil {
		if *model < time.Millisecond {
			return Timeouts{}, fmt.Errorf("model request timeout must be positive")
		}
		c.Timeouts.ModelRequest = *model
	}
	if err = c.Timeouts.defaults(); err != nil {
		return Timeouts{}, err
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return Timeouts{}, err
	}
	var doc yaml.Node
	if err = yaml.Unmarshal(body, &doc); err != nil {
		return Timeouts{}, err
	}
	root := doc.Content[0]
	var node *yaml.Node
	for i := 0; i < len(root.Content); i += 2 {
		if root.Content[i].Value == "timeouts" {
			node = root.Content[i+1]
		}
	}
	if node == nil {
		node = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "timeouts"}, node)
	}
	for name, val := range map[string]*time.Duration{"run": run, "model_request": model} {
		if val == nil {
			continue
		}
		found := false
		for i := 0; i < len(node.Content); i += 2 {
			if node.Content[i].Value == name {
				node.Content[i+1] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: val.String()}
				found = true
				break
			}
		}
		if !found {
			node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: val.String()})
		}
	}
	body, err = yaml.Marshal(&doc)
	if err != nil {
		return Timeouts{}, err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".timeouts-*")
	if err != nil {
		return Timeouts{}, err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(body); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	return c.Timeouts, err
}
