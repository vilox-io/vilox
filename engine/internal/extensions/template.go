package extensions

import (
	"errors"
	"regexp"

	"gopkg.in/yaml.v3"
)

var parameter = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// Render binds declared template inputs as string values in a Flow document.
// It does not interpolate executable TypeScript or interpret business fields.
func Render(source []byte, inputs map[string]string) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(source, &doc); err != nil {
		return nil, err
	}
	var bind func(*yaml.Node) error
	bind = func(node *yaml.Node) error {
		if node.Kind == yaml.ScalarNode && node.Tag == "!!str" {
			missing := false
			node.Value = parameter.ReplaceAllStringFunc(node.Value, func(token string) string {
				name := parameter.FindStringSubmatch(token)[1]
				value, ok := inputs[name]
				if !ok {
					missing = true
				}
				return value
			})
			if missing {
				return errors.New("PLUGIN_TEMPLATE_INPUT_REQUIRED")
			}
		}
		for _, child := range node.Content {
			if err := bind(child); err != nil {
				return err
			}
		}
		return nil
	}
	if err := bind(&doc); err != nil {
		return nil, err
	}
	return yaml.Marshal(&doc)
}
