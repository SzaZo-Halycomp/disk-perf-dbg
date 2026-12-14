package core

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"gopkg.in/yaml.v3"
)

// SetModuleEnabledInFile sets modules.<module>.enabled in the YAML file at
// path, creating the file or the keys when they are missing. It edits the
// YAML tree, so comments and other keys stay; spacing inside flow maps may
// be normalized. The result must still be a valid configuration, and it is
// written atomically (temp file + rename).
func SetModuleEnabledInFile(path, module string, enabled bool) error {
	return editConfigFile(path, func(root *yaml.Node) error {
		mods := mappingChild(root, "modules", 0) // 0 = block style
		mod := mappingChild(mods, module, yaml.FlowStyle)
		value := "false"
		if enabled {
			value = "true"
		}
		if v := mapValue(mod, "enabled"); v != nil {
			v.Kind, v.Tag, v.Value, v.Content = yaml.ScalarNode, "!!bool", value, nil
		} else {
			// Put "enabled" first, as everywhere else in the file.
			mod.Content = append([]*yaml.Node{
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "enabled"},
				{Kind: yaml.ScalarNode, Tag: "!!bool", Value: value},
			}, mod.Content...)
		}
		return nil
	})
}

// SetDiskWatchInFile saves disks.watch (ADR 005) in the YAML file at path,
// like SetModuleEnabledInFile.
func SetDiskWatchInFile(path string, list []WatchedDisk) error {
	return editConfigFile(path, func(root *yaml.Node) error {
		disks := mappingChild(root, "disks", 0)
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, d := range list {
			seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle,
				Content: []*yaml.Node{
					{Kind: yaml.ScalarNode, Tag: "!!str", Value: "id"}, {Kind: yaml.ScalarNode, Tag: "!!str", Value: d.ID},
					{Kind: yaml.ScalarNode, Tag: "!!str", Value: "name"}, {Kind: yaml.ScalarNode, Tag: "!!str", Value: d.Name, Style: yaml.DoubleQuotedStyle},
				}})
		}
		if v := mapValue(disks, "watch"); v != nil {
			*v = *seq
		} else {
			disks.Content = append(disks.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "watch"}, seq)
		}
		return nil
	})
}

// SetPingTargetsInFile saves modules.ping.targets (ADR 007) in the YAML
// file at path, like SetModuleEnabledInFile: a target with only an address
// as a plain string, others as {addr, name, layer, via}.
func SetPingTargetsInFile(path string, list []NetTarget) error {
	return editConfigFile(path, func(root *yaml.Node) error {
		mods := mappingChild(root, "modules", 0)
		ping := mappingChild(mods, "ping", yaml.FlowStyle)
		str := func(v string) *yaml.Node {
			return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v, Style: yaml.DoubleQuotedStyle}
		}
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		if ping.Style == yaml.FlowStyle {
			seq.Style = yaml.FlowStyle
		}
		for _, t := range list {
			if t.Name == "" && t.Layer == "" && t.Via == "" {
				seq.Content = append(seq.Content, str(t.Addr))
				continue
			}
			m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle}
			for _, kv := range [][2]string{{"addr", t.Addr}, {"name", t.Name}, {"layer", t.Layer}, {"via", t.Via}} {
				if kv[1] != "" {
					m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: kv[0]}, str(kv[1]))
				}
			}
			seq.Content = append(seq.Content, m)
		}
		if v := mapValue(ping, "targets"); v != nil {
			*v = *seq
		} else {
			ping.Content = append(ping.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "targets"}, seq)
		}
		return nil
	})
}

// SetSettingsInFile saves the Settings page's values (incidents and
// storage retention) in the YAML file at path, like SetModuleEnabledInFile.
func SetSettingsInFile(path string, st Settings) error {
	return editConfigFile(path, func(root *yaml.Node) error {
		storage := mappingChild(root, "storage", 0)
		setInt(storage, "raw_retention_days", st.RawRetentionDays)
		setInt(storage, "rollup_retention_days", st.RollupRetentionDays)
		inc := mappingChild(root, "incidents", 0)
		setInt(inc, "burst_minutes", st.Incidents.BurstMinutes)
		setScalar(inc, "mark_keyword", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: st.Incidents.MarkKeyword})
		th := mappingChild(inc, "thresholds", 0)
		t := st.Incidents.Thresholds
		setInt(th, "net_server_response_ms", t.NetServerResponseMs)
		setInt(th, "probe_commit_ms", t.ProbeCommitMs)
		setInt(th, "probe_connect_ms", t.ProbeConnectMs)
		setInt(th, "fsync_ms", t.FsyncMs)
		setInt(th, "statement_running_s", t.StatementRunningS)
		return nil
	})
}

func setInt(m *yaml.Node, key string, v int) {
	setScalar(m, key, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(v)})
}

// setScalar sets key in mapping m to v, keeping the comments of an old value.
func setScalar(m *yaml.Node, key string, v *yaml.Node) {
	if old := mapValue(m, key); old != nil {
		v.LineComment, v.HeadComment, v.FootComment = old.LineComment, old.HeadComment, old.FootComment
		*old = *v
		return
	}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
}

// editConfigFile reads the YAML file at path (or starts an empty one),
// lets edit change its top-level map, checks the result is a valid config
// and writes it atomically. Comments and other keys stay.
func editConfigFile(path string, edit func(root *yaml.Node) error) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var doc yaml.Node
	if len(bytes.TrimSpace(data)) > 0 {
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("%s: top level is not a map", path)
	}
	if err := edit(root); err != nil {
		return err
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	if _, err := ParseConfig(out.Bytes()); err != nil {
		return fmt.Errorf("edited config would be invalid: %w", err)
	}
	return writeFileAtomic(path, out.Bytes())
}

// mapValue returns the value node of key in mapping m, or nil.
func mapValue(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// mappingChild returns the mapping under key in m, adding it (or replacing an
// empty value) when needed.
func mappingChild(m *yaml.Node, key string, style yaml.Style) *yaml.Node {
	if v := mapValue(m, key); v != nil {
		if v.Kind != yaml.MappingNode {
			*v = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: style}
		}
		return v
	}
	v := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: style}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
	return v
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, ".fbmon.yaml.*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
