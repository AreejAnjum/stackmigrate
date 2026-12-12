// Package tfplan reads the JSON that `terraform show -json` (or `tofu show
// -json`) prints, either for a saved plan or for the current state.
//
// The JSON format is documented and stable, which makes it a better input than
// parsing HCL: variables, locals, count and for_each are already resolved, so
// a resource's values are the values AWS will actually see.
package tfplan

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

// Resource is one managed resource with its resolved attribute values.
type Resource struct {
	Address string         // e.g. module.db.aws_db_instance.main
	Type    string         // e.g. aws_db_instance
	Name    string         // e.g. main
	Index   any            // count or for_each key, nil if neither
	Values  map[string]any // attribute values; unknown values are absent

	module string // module path without the resource part, "" for root
	refs   map[string][]string
}

// Plan is the part of the JSON document stackmigrate uses.
type Plan struct {
	Resources []Resource
	Region    string // AWS region from the provider block, if it was a constant
}

type document struct {
	FormatVersion string `json:"format_version"`
	PlannedValues *struct {
		RootModule module `json:"root_module"`
	} `json:"planned_values"`
	Values *struct {
		RootModule module `json:"root_module"`
	} `json:"values"`
	Configuration struct {
		ProviderConfig map[string]struct {
			Name        string                `json:"name"`
			Expressions map[string]expression `json:"expressions"`
		} `json:"provider_config"`
		RootModule configModule `json:"root_module"`
	} `json:"configuration"`
}

type module struct {
	Address      string     `json:"address"`
	Resources    []resource `json:"resources"`
	ChildModules []module   `json:"child_modules"`
}

type resource struct {
	Address string         `json:"address"`
	Mode    string         `json:"mode"`
	Type    string         `json:"type"`
	Name    string         `json:"name"`
	Index   any            `json:"index"`
	Values  map[string]any `json:"values"`
}

type configModule struct {
	Resources   []configResource `json:"resources"`
	ModuleCalls map[string]struct {
		Module configModule `json:"module"`
	} `json:"module_calls"`
}

type configResource struct {
	Address     string                `json:"address"`
	Expressions map[string]expression `json:"expressions"`
}

type expression struct {
	ConstantValue any      `json:"constant_value"`
	References    []string `json:"references"`
}

// Read parses a plan or state document.
func Read(r io.Reader) (*Plan, error) {
	var doc document
	if err := json.NewDecoder(r).Decode(&doc); err != nil {
		return nil, fmt.Errorf("not valid JSON: %w", err)
	}
	if doc.FormatVersion == "" {
		return nil, errors.New("no format_version: expected the output of `terraform show -json`")
	}

	var root *module
	switch {
	case doc.PlannedValues != nil:
		root = &doc.PlannedValues.RootModule
	case doc.Values != nil:
		root = &doc.Values.RootModule
	default:
		return nil, errors.New("document has neither planned_values nor values: is the plan empty?")
	}

	refs := map[string]map[string][]string{}
	collectRefs(doc.Configuration.RootModule, "", refs)

	p := &Plan{}
	var walk func(m module)
	walk = func(m module) {
		for _, r := range m.Resources {
			if r.Mode != "managed" {
				continue // data sources describe what exists, they are not migrated
			}
			cfgAddr := configAddress(m.Address, r.Type, r.Name)
			p.Resources = append(p.Resources, Resource{
				Address: r.Address,
				Type:    r.Type,
				Name:    r.Name,
				Index:   r.Index,
				Values:  r.Values,
				module:  m.Address,
				refs:    refs[cfgAddr],
			})
		}
		for _, c := range m.ChildModules {
			walk(c)
		}
	}
	walk(*root)
	sort.SliceStable(p.Resources, func(i, j int) bool { return p.Resources[i].Address < p.Resources[j].Address })

	for key, pc := range doc.Configuration.ProviderConfig {
		if key != "aws" && pc.Name != "aws" {
			continue
		}
		if s, ok := pc.Expressions["region"].ConstantValue.(string); ok {
			p.Region = s
		}
	}
	return p, nil
}

// collectRefs records, for every resource in the configuration, which other
// resources each attribute refers to. The plan's values for such attributes
// are often unknown (an ID that only exists after apply), but the reference
// tells us which resource it points at.
func collectRefs(m configModule, prefix string, out map[string]map[string][]string) {
	for _, r := range m.Resources {
		attrs := map[string][]string{}
		for name, e := range r.Expressions {
			for _, ref := range e.References {
				attrs[name] = append(attrs[name], prefixRef(prefix, ref))
			}
		}
		out[prefixRef(prefix, r.Address)] = attrs
	}
	for name, call := range m.ModuleCalls {
		collectRefs(call.Module, prefixRef(prefix, "module."+name), out)
	}
}

func prefixRef(prefix, ref string) string {
	if prefix == "" {
		return ref
	}
	return prefix + "." + ref
}

// modulePath turns a module instance address like module.db[0].module.x into
// the configuration path module.db.module.x.
func modulePath(moduleAddr string) string {
	var parts []string
	for _, p := range strings.Split(moduleAddr, ".") {
		if p == "" {
			continue
		}
		if i := strings.IndexByte(p, '['); i >= 0 {
			p = p[:i]
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, ".")
}

func configAddress(moduleAddr, typ, name string) string {
	return prefixRef(modulePath(moduleAddr), typ+"."+name)
}

// References returns the resources (as type.name, within the same module) that
// attribute attr of r refers to, e.g. ["aws_security_group.web"].
func (r Resource) References(attr string) []string {
	prefix := modulePath(r.module)
	seen := map[string]bool{}
	var out []string
	for _, ref := range r.refs[attr] {
		if prefix != "" {
			ref = strings.TrimPrefix(ref, prefix+".")
		}
		parts := strings.Split(ref, ".")
		if len(parts) < 2 || parts[0] == "var" || parts[0] == "local" || parts[0] == "module" || parts[0] == "data" {
			continue
		}
		target := parts[0] + "." + parts[1]
		if !seen[target] {
			seen[target] = true
			out = append(out, target)
		}
	}
	return out
}

// String returns the value of attr if it is a non-empty string.
func (r Resource) String(attr string) string {
	s, _ := r.Values[attr].(string)
	return s
}

// Number returns the value of attr as a float64, or 0.
func (r Resource) Number(attr string) float64 {
	f, _ := r.Values[attr].(float64)
	return f
}

// Bool returns the value of attr, or false.
func (r Resource) Bool(attr string) bool {
	b, _ := r.Values[attr].(bool)
	return b
}

// List returns attr as a list of objects, the shape Terraform uses for nested
// blocks like ingress { ... }.
func (r Resource) List(attr string) []map[string]any {
	raw, _ := r.Values[attr].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// Strings returns attr as a list of strings.
func (r Resource) Strings(attr string) []string {
	raw, _ := r.Values[attr].([]any)
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// Key is type.name, plus the index for count and for_each resources. It is
// unique within a module and stable across runs.
func (r Resource) Key() string {
	k := r.Type + "." + r.Name
	switch idx := r.Index.(type) {
	case nil:
	case float64:
		k += fmt.Sprintf("[%d]", int(idx))
	default:
		k += fmt.Sprintf("[%v]", idx)
	}
	return k
}

// Module returns the module address, "" for the root module.
func (r Resource) Module() string { return r.module }
