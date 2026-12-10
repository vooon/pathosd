package config

import "github.com/itchyny/gojq"

// CompileJQ parses and compiles a jq expression. Compiling catches what
// parsing alone does not (unknown functions, undefined variables), and the
// compiled code is what the checks run, once per probe, without recompiling.
func CompileJQ(expr string) (*gojq.Code, error) {
	query, err := gojq.Parse(expr)
	if err != nil {
		return nil, err
	}
	return gojq.Compile(query)
}
