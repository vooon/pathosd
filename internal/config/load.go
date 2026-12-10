package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/goccy/go-yaml"
)

// Load reads a config file, detects format by extension, parses, applies defaults, and validates.
func Load(path string) (*Config, error) {
	cfg, _, err := LoadRaw(path)
	return cfg, err
}

// LoadRaw is Load that also returns the file's bytes as read, before
// placeholder expansion, so a caller can tell whether the file changed.
func LoadRaw(path string) (*Config, []byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("reading config: %w", err)
	}
	cfg, err := loadBytes(raw, path)
	if err != nil {
		return nil, raw, err
	}
	return cfg, raw, nil
}

func loadBytes(data []byte, path string) (*Config, error) {
	var err error

	expanded, err := expandEnvPlaceholders(data)
	if err != nil {
		return nil, fmt.Errorf("expanding environment placeholders: %w", err)
	}

	// A YAML error quotes the lines around it. Once placeholders are
	// expanded those lines can hold secrets, and the error travels to the
	// log, /status and the reload API, so the excerpt is dropped then.
	cfg, err := parse(expanded, detectFormat(path), bytes.Equal(expanded, data))
	if err != nil {
		return nil, fmt.Errorf("parsing config %s: %w", path, err)
	}

	ApplyDefaults(cfg)

	if errs := Validate(cfg); len(errs) > 0 {
		var sb strings.Builder
		sb.WriteString("config validation failed:\n")
		for _, e := range errs {
			sb.WriteString("  - ")
			sb.WriteString(e.Error())
			sb.WriteString("\n")
		}
		return nil, fmt.Errorf("%s", sb.String())
	}

	return cfg, nil
}

// hiddenKeyPrefix marks YAML keys the strict decoder ignores at any level,
// e.g. ".common_check: &check {...}" holding an anchor for later use.
const hiddenKeyPrefix = "."

// Parse decodes raw bytes into Config using the specified format. Does not apply defaults or validate.
func Parse(data []byte, format string) (*Config, error) {
	return parse(data, format, true)
}

func parse(data []byte, format string, quoteSource bool) (*Config, error) {
	var cfg Config

	switch format {
	case "yaml":
		// Unknown keys are errors, so a typo cannot silently fall back to
		// a default. Keys starting with "." are skipped: they hold blocks
		// that exist only to be referenced through anchors.
		err := yaml.UnmarshalWithOptions(data, &cfg, yaml.DisallowUnknownField(), yaml.AllowFieldPrefixes(hiddenKeyPrefix))
		if err != nil {
			if !quoteSource {
				// Position and message only, no source lines.
				return nil, fmt.Errorf("YAML parse error: %s", yaml.FormatError(err, false, false))
			}
			return nil, fmt.Errorf("YAML parse error: %w", err)
		}
	case "toml":
		md, err := toml.Decode(string(data), &cfg)
		if err != nil {
			return nil, fmt.Errorf("TOML parse error: %w", err)
		}
		if undecoded := md.Undecoded(); len(undecoded) > 0 {
			keys := make([]string, len(undecoded))
			for i, k := range undecoded {
				keys[i] = k.String()
			}
			return nil, fmt.Errorf("TOML parse error: unknown key(s): %s", strings.Join(keys, ", "))
		}
	default:
		return nil, fmt.Errorf("unsupported config format %q (use .yaml, .yml, .json, or .toml)", format)
	}

	return &cfg, nil
}

func detectFormat(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".yaml", ".yml", ".json":
		return "yaml"
	case ".toml":
		return "toml"
	default:
		return ext
	}
}

var envPlaceholderRE = regexp.MustCompile(`%\{([A-Za-z_][A-Za-z0-9_]*)\}`)

func expandEnvPlaceholders(data []byte) ([]byte, error) {
	const escapedPrefixSentinel = "\x00pathosd-escaped-percent-lbrace\x00"

	input := strings.ReplaceAll(string(data), "%%{", escapedPrefixSentinel)
	missing := map[string]struct{}{}

	output := envPlaceholderRE.ReplaceAllStringFunc(input, func(match string) string {
		submatches := envPlaceholderRE.FindStringSubmatch(match)
		if len(submatches) != 2 {
			return match
		}

		envName := submatches[1]
		if value, ok := os.LookupEnv(envName); ok {
			return value
		}

		missing[envName] = struct{}{}
		return match
	})

	if len(missing) > 0 {
		names := make([]string, 0, len(missing))
		for name := range missing {
			names = append(names, name)
		}
		slices.Sort(names)
		return nil, fmt.Errorf("missing environment variables for placeholders: %s", strings.Join(names, ", "))
	}

	output = strings.ReplaceAll(output, escapedPrefixSentinel, "%{")
	return []byte(output), nil
}
