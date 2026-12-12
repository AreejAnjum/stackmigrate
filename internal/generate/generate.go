// Package generate writes the STACKIT OpenTofu module: versions.tf with the
// provider, variables.tf with the inputs the mapping needs, and main.tf with
// the resources.
package generate

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"

	"github.com/AreejAnjum/stackmigrate/internal/mapping"
)

// ProviderVersion is the STACKIT provider constraint written into versions.tf.
const ProviderVersion = "~> 0.94"

// Files returns the generated files by name.
func Files(res *mapping.Result) map[string][]byte {
	return map[string][]byte{
		"versions.tf":  versions(res.Region),
		"variables.tf": variables(res.Variables),
		"main.tf":      hclwrite.Format(res.Resources.Bytes()),
	}
}

// Write writes the files into dir, creating it if needed. It refuses to
// overwrite existing .tf files so hand edits are never lost.
func Write(dir string, res *mapping.Result) ([]string, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	files := Files(res)
	var written []string
	for _, name := range []string{"versions.tf", "variables.tf", "main.tf"} {
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); err == nil {
			return written, fmt.Errorf("%s already exists, refusing to overwrite it", path)
		}
		if err := os.WriteFile(path, files[name], 0o600); err != nil {
			return written, err
		}
		written = append(written, path)
	}
	return written, nil
}

func versions(region string) []byte {
	f := hclwrite.NewEmptyFile()
	body := f.Body()

	tf := body.AppendNewBlock("terraform", nil).Body()
	tf.SetAttributeValue("required_version", cty.StringVal(">= 1.8"))
	providers := tf.AppendNewBlock("required_providers", nil).Body()
	providers.SetAttributeValue("stackit", cty.ObjectVal(map[string]cty.Value{
		"source":  cty.StringVal("stackitcloud/stackit"),
		"version": cty.StringVal(ProviderVersion),
	}))

	body.AppendNewline()
	p := body.AppendNewBlock("provider", []string{"stackit"}).Body()
	p.SetAttributeValue("default_region", cty.StringVal(region))
	p.AppendUnstructuredTokens(hclwrite.Tokens{{
		Type:  hclsyntax.TokenComment,
		Bytes: []byte("# Credentials come from STACKIT_SERVICE_ACCOUNT_KEY_PATH or `stackit auth login`.\n"),
	}})
	return hclwrite.Format(f.Bytes())
}

func variables(vars []mapping.Variable) []byte {
	f := hclwrite.NewEmptyFile()
	body := f.Body()
	for i, v := range vars {
		if i > 0 {
			body.AppendNewline()
		}
		b := body.AppendNewBlock("variable", []string{v.Name}).Body()
		b.SetAttributeValue("description", cty.StringVal(v.Description))
		b.SetAttributeRaw("type", typeTokens(v.Type))
		if v.Default != nil {
			b.SetAttributeRaw("default", v.Default)
		}
	}
	return hclwrite.Format(f.Bytes())
}

// typeTokens writes a type expression such as list(string) as is.
func typeTokens(expr string) hclwrite.Tokens {
	parsed, diags := hclsyntax.ParseExpression([]byte(expr), "type", hcl.InitialPos)
	if diags.HasErrors() || parsed == nil {
		return hclwrite.TokensForIdentifier("string")
	}
	return hclwrite.Tokens{{Type: hclsyntax.TokenIdent, Bytes: []byte(expr)}}
}
