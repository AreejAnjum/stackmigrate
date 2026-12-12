// Package mapping turns AWS resources into STACKIT resources.
//
// Every AWS resource gets a Finding that says how well it maps:
//
//	direct    an equivalent STACKIT resource was generated and should work
//	partial   a STACKIT resource was generated, but something needs a person
//	          (an image to pick, data to copy, an API the app must switch to)
//	manual    nothing was generated: there is no equivalent, a decision is needed
//	absorbed  nothing is needed on STACKIT, the concept is part of another
//	          resource or built into the platform
//
// The rules are deliberately conservative. A generated resource that is
// wrong costs more than one that is missing, so anything uncertain becomes
// partial with a TODO, or manual.
package mapping

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"

	"github.com/AreejAnjum/stackmigrate/internal/catalog"
	"github.com/AreejAnjum/stackmigrate/internal/tfplan"
)

// Status says how well an AWS resource maps.
type Status string

// Possible statuses, from best to worst.
const (
	Direct   Status = "direct"
	Absorbed Status = "absorbed"
	Partial  Status = "partial"
	Manual   Status = "manual"
)

// Finding is the result for one AWS resource.
type Finding struct {
	Address string   `json:"address"`
	Type    string   `json:"type"`
	Status  Status   `json:"status"`
	Target  string   `json:"target"`
	Notes   []string `json:"notes,omitempty"`
}

// Variable is an input variable the generated code needs.
type Variable struct {
	Name        string
	Type        string // HCL type expression, e.g. "string"
	Description string
	Default     hclwrite.Tokens // nil means required
}

// Result is everything the mapping produced.
type Result struct {
	AWSRegion  string
	Region     string // STACKIT region
	RegionNote string
	Findings   []Finding
	Resources  *hclwrite.File
	Variables  []Variable
}

type rule func(c *ctx, r tfplan.Resource) Finding

// ctx carries state between rules: labels already used, and which STACKIT
// resource each AWS resource became, so later rules can refer to it.
type ctx struct {
	region string
	plan   *tfplan.Plan
	body   *hclwrite.Body
	labels map[string]bool
	// created maps "module|aws_type.name" to the STACKIT reference prefix,
	// e.g. "stackit_security_group.web".
	created   map[string]string
	vars      map[string]Variable
	singleton map[string]string // shared instances, e.g. one Secrets Manager
}

// Map runs every rule over the plan.
func Map(plan *tfplan.Plan) *Result {
	region, note := catalog.Region(plan.Region)
	file := hclwrite.NewEmptyFile()
	c := &ctx{
		region:    region,
		plan:      plan,
		body:      file.Body(),
		labels:    map[string]bool{},
		created:   map[string]string{},
		vars:      map[string]Variable{},
		singleton: map[string]string{},
	}
	c.variable(Variable{Name: "project_id", Type: "string", Description: "STACKIT project ID."})

	// Rules run in dependency order, so that a server can refer to the
	// network and the security group created before it.
	resources := append([]tfplan.Resource(nil), plan.Resources...)
	sort.SliceStable(resources, func(i, j int) bool {
		return priority(resources[i].Type) < priority(resources[j].Type)
	})

	res := &Result{AWSRegion: plan.Region, Region: region, RegionNote: note, Resources: file}
	for _, r := range resources {
		f := c.apply(r)
		f.Address, f.Type = r.Address, r.Type
		res.Findings = append(res.Findings, f)
	}
	sort.SliceStable(res.Findings, func(i, j int) bool { return res.Findings[i].Address < res.Findings[j].Address })

	for _, name := range []string{"project_id", "image_id", "allowed_cidrs", "dns_contact_email"} {
		if v, ok := c.vars[name]; ok {
			res.Variables = append(res.Variables, v)
		}
	}
	return res
}

func (c *ctx) apply(r tfplan.Resource) Finding {
	if !strings.HasPrefix(r.Type, "aws_") {
		return Finding{Status: Absorbed, Target: "unchanged", Notes: []string{"not an AWS resource, keep it as it is"}}
	}
	if fn, ok := rules[r.Type]; ok {
		return fn(c, r)
	}
	for _, m := range manualByPrefix {
		if strings.HasPrefix(r.Type, m.prefix) {
			return Finding{Status: m.status, Target: m.target, Notes: []string{m.note}}
		}
	}
	return Finding{Status: Manual, Target: "unknown", Notes: []string{"no rule for this resource type yet, review by hand"}}
}

var order = []string{
	"aws_vpc", "aws_subnet", "aws_security_group", "aws_key_pair", "aws_route53_zone",
	"aws_eks_cluster", "aws_instance", "aws_ebs_volume",
}

func priority(typ string) int {
	for i, t := range order {
		if t == typ {
			return i
		}
	}
	return len(order)
}

var invalidLabel = regexp.MustCompile(`[^a-zA-Z0-9_]+`)

// label returns a unique HCL label for r within typ, built from the module
// path, the resource name and the index: module.db.aws_db_instance.main
// becomes db_main.
func (c *ctx) label(typ string, r tfplan.Resource) string {
	var parts []string
	for _, p := range strings.Split(r.Module(), ".") {
		if p != "" && p != "module" {
			parts = append(parts, p)
		}
	}
	parts = append(parts, r.Name)
	if r.Index != nil {
		parts = append(parts, fmt.Sprint(r.Index))
	}
	return c.unique(typ, strings.Join(parts, "_"))
}

// unique cleans base into a valid HCL label and appends a number if typ
// already has a resource with that label.
func (c *ctx) unique(typ, base string) string {
	base = strings.Trim(invalidLabel.ReplaceAllString(base, "_"), "_")
	if base == "" || (base[0] >= '0' && base[0] <= '9') {
		base = "r_" + base
	}
	l := base
	for i := 2; c.labels[typ+"."+l]; i++ {
		l = fmt.Sprintf("%s_%d", base, i)
	}
	c.labels[typ+"."+l] = true
	return l
}

func refKey(module, awsRef string) string { return module + "|" + awsRef }

// remember records that AWS resource r became STACKIT resource typ.label,
// under its full key (aws_instance.app[1]) and, for the first instance of a
// counted resource, under the plain name (aws_instance.app) that references
// to the whole resource use.
func (c *ctx) remember(r tfplan.Resource, typ, label string) {
	c.rememberAs(r, "", typ+"."+label)
}

func (c *ctx) rememberAs(r tfplan.Resource, prefix, value string) {
	c.created[refKey(r.Module(), prefix+r.Key())] = value
	k := refKey(r.Module(), prefix+r.Type+"."+r.Name)
	if _, ok := c.created[k]; !ok {
		c.created[k] = value
	}
}

// lookup returns the STACKIT resource that the AWS resources referenced by
// r's attribute became, e.g. ["stackit_security_group.web"].
func (c *ctx) lookup(r tfplan.Resource, attr string) []string {
	var out []string
	for _, ref := range r.References(attr) {
		if s, ok := c.created[refKey(r.Module(), ref)]; ok {
			out = append(out, s)
		}
	}
	return out
}

func (c *ctx) variable(v Variable) {
	if _, ok := c.vars[v.Name]; !ok {
		c.vars[v.Name] = v
	}
}

// attr is one attribute of a generated block.
type attr struct {
	name   string
	tokens hclwrite.Tokens
}

func a(name string, t hclwrite.Tokens) attr { return attr{name, t} }

func str(s string) hclwrite.Tokens { return hclwrite.TokensForValue(cty.StringVal(s)) }

func num(n float64) hclwrite.Tokens { return hclwrite.TokensForValue(cty.NumberFloatVal(n)) }

func boolean(b bool) hclwrite.Tokens { return hclwrite.TokensForValue(cty.BoolVal(b)) }

func strList(items []string) hclwrite.Tokens {
	vals := make([]hclwrite.Tokens, 0, len(items))
	for _, s := range items {
		vals = append(vals, str(s))
	}
	return hclwrite.TokensForTuple(vals)
}

// ref turns "stackit_network.app.network_id" or "var.project_id" into a
// traversal expression.
func ref(path string) hclwrite.Tokens {
	parts := strings.Split(path, ".")
	tr := hcl.Traversal{hcl.TraverseRoot{Name: parts[0]}}
	for _, p := range parts[1:] {
		tr = append(tr, hcl.TraverseAttr{Name: p})
	}
	return hclwrite.TokensForTraversal(tr)
}

func refList(paths []string) hclwrite.Tokens {
	vals := make([]hclwrite.Tokens, 0, len(paths))
	for _, p := range paths {
		vals = append(vals, ref(p))
	}
	return hclwrite.TokensForTuple(vals)
}

func obj(attrs ...attr) hclwrite.Tokens {
	items := make([]hclwrite.ObjectAttrTokens, 0, len(attrs))
	for _, at := range attrs {
		items = append(items, hclwrite.ObjectAttrTokens{Name: hclwrite.TokensForIdentifier(at.name), Value: at.tokens})
	}
	return hclwrite.TokensForObject(items)
}

func comment(text string) hclwrite.Tokens {
	var toks hclwrite.Tokens
	for _, line := range strings.Split(text, "\n") {
		toks = append(toks, &hclwrite.Token{Type: hclsyntax.TokenComment, Bytes: []byte("# " + line + "\n")})
	}
	return toks
}

// resourcesWithoutProject do not take a project_id.
var resourcesWithoutProject = map[string]bool{"stackit_key_pair": true}

// resource appends a resource block. Each source line goes into a comment
// above the block, so a reader of the generated code knows where it came
// from, followed by any TODOs.
func (c *ctx) resource(typ, label, source string, todos []string, attrs ...attr) {
	if len(c.body.Blocks()) > 0 || len(c.body.Attributes()) > 0 {
		c.body.AppendNewline()
	}
	c.body.AppendUnstructuredTokens(comment("from " + source))
	for _, t := range todos {
		c.body.AppendUnstructuredTokens(comment("TODO: " + t))
	}
	b := c.body.AppendNewBlock("resource", []string{typ, label}).Body()
	if !resourcesWithoutProject[typ] {
		b.SetAttributeRaw("project_id", ref("var.project_id"))
	}
	for _, at := range attrs {
		b.SetAttributeRaw(at.name, at.tokens)
	}
}

// name returns the Name tag, falling back to an attribute and then the label.
func name(r tfplan.Resource, attr, fallback string) string {
	if tags, ok := r.Values["tags"].(map[string]any); ok {
		if n, ok := tags["Name"].(string); ok && n != "" {
			return n
		}
	}
	if attr != "" {
		if s := r.String(attr); s != "" {
			return s
		}
	}
	return fallback
}

// Score is the share of resources that need no or little work, from 0 to 100.
// partial counts half.
func (r *Result) Score() int {
	if len(r.Findings) == 0 {
		return 100
	}
	var points float64
	for _, f := range r.Findings {
		switch f.Status {
		case Direct, Absorbed:
			points += 1
		case Partial:
			points += 0.5
		}
	}
	return int(points / float64(len(r.Findings)) * 100)
}

// Counts returns how many findings have each status.
func (r *Result) Counts() map[Status]int {
	out := map[Status]int{}
	for _, f := range r.Findings {
		out[f.Status]++
	}
	return out
}
