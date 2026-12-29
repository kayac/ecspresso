package ecspresso

import (
	"fmt"
	"os"
	"strings"

	"github.com/google/go-jsonnet"
	"github.com/google/go-jsonnet/ast"
)

func DefaultJsonnetNativeFuncs() []*jsonnet.NativeFunction {
	return []*jsonnet.NativeFunction{
		{
			Name:   "env",
			Params: []ast.Identifier{"name", "default"},
			Func: func(args []any) (any, error) {
				key, ok := args[0].(string)
				if !ok {
					return nil, fmt.Errorf("env: name must be a string")
				}
				if v := os.Getenv(key); v != "" {
					return v, nil
				}
				return args[1], nil
			},
		},
		{
			Name:   "must_env",
			Params: []ast.Identifier{"name"},
			Func: func(args []any) (any, error) {
				key, ok := args[0].(string)
				if !ok {
					return nil, fmt.Errorf("must_env: name must be a string")
				}
				if v, ok := os.LookupEnv(key); ok {
					return v, nil
				}
				return nil, fmt.Errorf("must_env: %s is not set", key)
			},
		},
	}
}

// templateSafeNativeFunction wraps f to escape "{{" in its result.
// The output of Jsonnet is rendered as a template, so a value that a native
// function reads from outside (e.g. an SSM parameter) must not run as a
// template action. The escaped "{{" renders back to "{{".
func templateSafeNativeFunction(f *jsonnet.NativeFunction) *jsonnet.NativeFunction {
	return &jsonnet.NativeFunction{
		Name:   f.Name,
		Params: f.Params,
		Func: func(args []any) (any, error) {
			v, err := f.Func(args)
			if err != nil {
				return nil, err
			}
			return escapeTemplateDelimsInValue(v), nil
		},
	}
}

// escapeTemplateDelimsInValue escapes "{{" in the strings in v, including the
// keys and the elements of objects and arrays.
func escapeTemplateDelimsInValue(v any) any {
	switch v := v.(type) {
	case string:
		return strings.ReplaceAll(v, "{{", templateDelimEscape)
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = escapeTemplateDelimsInValue(e)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, e := range v {
			out[strings.ReplaceAll(k, "{{", templateDelimEscape)] = escapeTemplateDelimsInValue(e)
		}
		return out
	default:
		return v
	}
}
