package acp

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// adapterFile is an agent's quirks declared as data (US-011,
// docs/acp-adapters.md). It has no field for a hook, a script or any
// coordinator check: a quirk it cannot express is a new operation here, never
// code in the file.
type adapterFile struct {
	Command       string         `yaml:"command"`
	BinarySibling string         `yaml:"binary_sibling"`
	Args          []string       `yaml:"args"`
	Egress        []string       `yaml:"egress"`
	AuthMethod    string         `yaml:"auth_method"`
	NoUsage       bool           `yaml:"no_usage"`
	MCPFromHome   bool           `yaml:"mcp_from_home"`
	Model         adapterModel   `yaml:"model"`
	Login         *adapterLogin  `yaml:"login"`
	Seed          []string       `yaml:"seed"`
	Files         []adapterWrite `yaml:"files"`
	Env           map[string]any `yaml:"env"`
	Tools         adapterTools   `yaml:"tools"`
	QuotaErrors   []string       `yaml:"quota_errors"`
}

type adapterModel struct {
	Reported bool   `yaml:"reported"`
	Provider string `yaml:"provider"`
	// Endpoint is a model server on this machine, forwarded into the jail.
	Endpoint string `yaml:"endpoint"`
}

type adapterLogin struct {
	File          string   `yaml:"file"`
	Under         string   `yaml:"under"`
	Entries       []string `yaml:"entries"`
	SelectedField string   `yaml:"selected_field"`
}

type adapterWrite struct {
	Path string  `yaml:"path"`
	Text *string `yaml:"text"`
	JSON any     `yaml:"json"`
}

type adapterTools struct {
	Separator     string   `yaml:"separator"`
	PathFields    []string `yaml:"path_fields"`
	ContentFields []string `yaml:"content_fields"`
	CommandFields []string `yaml:"command_fields"`
}

// ParseAdapter compiles the adapter called name. Errors name the adapter and
// the field, so a mistake is reported once at load, not when a call starts.
func ParseAdapter(name string, data []byte) (Preset, error) {
	var f adapterFile
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	err := dec.Decode(&f)
	switch {
	case errors.Is(err, io.EOF):
		err = errors.New("the file is empty")
	case err == nil && !errors.Is(dec.Decode(new(any)), io.EOF):
		err = errors.New("want one YAML document")
	case err == nil:
		err = f.validate()
	}
	if err != nil {
		return Preset{}, fmt.Errorf("acp: adapter %s: %w", name, err)
	}
	return f.preset(name), nil
}

func (f adapterFile) preset(name string) Preset {
	p := Preset{
		Command: f.Command, Allow: f.Egress, Endpoint: f.Model.Endpoint, AuthMethod: f.AuthMethod, NoUsage: f.NoUsage,
		MCPFromHome: f.MCPFromHome, ModelOption: f.Model.Reported, QuotaErrors: f.QuotaErrors,
		Tools: ToolNames{Separator: f.Tools.Separator, PathFields: f.Tools.PathFields,
			ContentFields: f.Tools.ContentFields, CommandFields: f.Tools.CommandFields},
		Home: func(l Launch) ([]string, error) { return f.home(name, l) },
	}
	if f.Login != nil {
		p.Credentials = f.Login.File
	}
	if f.BinarySibling != "" {
		p.Binary = func(found string) (string, error) { return siblingBinary(found, f.BinarySibling) }
	}
	if f.Model.Provider != "" {
		p.ModelCheck = func(model string) error { return checkModel(name, f.Model.Provider, model) }
	}
	return p
}

// checkModel requires provider/model with the one provider the adapter's login
// and egress allowlist are for; another would only be refused at egress.
func checkModel(name, want, model string) error {
	provider, id, ok := strings.Cut(model, "/")
	if !ok || id == "" {
		return fmt.Errorf("acp: %s model %q must be provider/model", name, model)
	}
	if provider != want {
		return fmt.Errorf("acp: %s runs %q only; model %q names provider %q", name, want, model, provider)
	}
	return nil
}

var (
	envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// toolSeparators are the ways an agent may join "agentd" and a tool name.
	toolSeparators = []string{"", "_", "__", "-", ".", "/", ":"}
)

func (f adapterFile) validate() error {
	if f.Command == "" || filepath.Base(f.Command) != f.Command {
		return fmt.Errorf("command %q must be a name on PATH, not a path", f.Command)
	}
	if f.BinarySibling != "" && (filepath.Base(f.BinarySibling) != f.BinarySibling || f.BinarySibling == "..") {
		return fmt.Errorf("binary_sibling %q must be a file name", f.BinarySibling)
	}
	for _, host := range f.Egress {
		if err := checkHostPort(host); err != nil {
			return err
		}
	}
	if f.Model.Endpoint != "" {
		if err := checkEndpoint(f.Model.Endpoint); err != nil {
			return err
		}
	}
	if !slices.Contains(toolSeparators, f.Tools.Separator) {
		return fmt.Errorf("tools.separator %q must be one of %q", f.Tools.Separator, toolSeparators[1:])
	}
	for _, text := range f.QuotaErrors {
		if strings.TrimSpace(text) == "" { // it would match every error
			return errors.New("quota_errors has a blank text")
		}
	}
	if err := f.validateLogin(); err != nil {
		return err
	}
	return f.validateHome()
}

func (f adapterFile) validateLogin() error {
	l := f.Login
	if l == nil {
		return nil
	}
	if err := checkHomePath("login.file", l.File); err != nil {
		return err
	}
	if len(l.Entries) == 0 || slices.Contains(l.Entries, "") {
		return errors.New("login.entries must name the entries to copy")
	}
	if l.SelectedField != "" && l.Under == "" {
		return errors.New("login.selected_field needs login.under: it is written next to the entries")
	}
	return nil
}

// validateHome checks what home writes and runs: its paths, and every
// placeholder in args, files and env.
func (f adapterFile) validateHome() error {
	for _, path := range f.Seed {
		if err := checkHomePath("seed", path); err != nil {
			return err
		}
	}
	for _, arg := range f.Args {
		if err := f.checkValue(arg); err != nil {
			return fmt.Errorf("args: %w", err)
		}
	}
	for _, w := range f.Files {
		if err := checkHomePath("files.path", w.Path); err != nil {
			return err
		}
		if (w.Text == nil) == (w.JSON == nil) {
			return fmt.Errorf("files %s needs either text or json", w.Path)
		}
		value := w.JSON
		if w.Text != nil {
			value = *w.Text
		}
		if err := f.checkValue(value); err != nil {
			return fmt.Errorf("files %s: %w", w.Path, err)
		}
	}
	for key, value := range f.Env {
		if !envName.MatchString(key) {
			return fmt.Errorf("env name %q is not a variable name", key)
		}
		switch value.(type) {
		case string, map[string]any:
		default:
			return fmt.Errorf("env %s must be a string (quote it) or a map sent as JSON", key)
		}
		if err := f.checkValue(value); err != nil {
			return fmt.Errorf("env %s: %w", key, err)
		}
	}
	return nil
}

// checkValue checks the placeholders of a string or a JSON tree.
func (f adapterFile) checkValue(v any) error {
	switch v := v.(type) {
	case string:
		return f.checkPlaceholders(v)
	case []any:
		for _, item := range v {
			if err := f.checkValue(item); err != nil {
				return err
			}
		}
	case map[string]any:
		for key, item := range v {
			if name := placeholder.FindString(key); name != "" {
				return fmt.Errorf("placeholder %s is in a key; only values take one", name)
			}
			if err := f.checkValue(item); err != nil {
				return err
			}
		}
	case map[any]any:
		return errors.New("a JSON key must be a string")
	}
	return nil
}

func (f adapterFile) checkPlaceholders(text string) error {
	known := map[string]bool{"{{home}}": true, "{{model}}": true, "{{login}}": f.Login != nil, "{{mcp_url}}": f.MCPFromHome, "{{model_url}}": f.Model.Endpoint != ""}
	for _, name := range placeholder.FindAllString(text, -1) {
		usable, exists := known[name]
		switch {
		case !exists:
			return fmt.Errorf("unknown placeholder %s", name)
		case !usable:
			return fmt.Errorf("%s needs login (for {{login}}), mcp_from_home: true (for {{mcp_url}}) or model.endpoint (for {{model_url}})", name)
		}
	}
	return nil
}

func checkHostPort(entry string) error {
	host, port, err := net.SplitHostPort(entry)
	if err != nil {
		return fmt.Errorf("egress %q must be host:port", entry)
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 || host == "" || strings.ContainsAny(host, "*/@ ") {
		return fmt.Errorf("egress %q must be one host and a port number", entry)
	}
	return nil
}

// checkEndpoint accepts one port on the host's own loopback: any other host is
// egress, which has its own allowlist.
func checkEndpoint(endpoint string) error {
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		return fmt.Errorf("model.endpoint %q must be host:port, not a url", endpoint)
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return fmt.Errorf("model.endpoint %q needs a port number", endpoint)
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("model.endpoint %q must be on this machine: 127.0.0.1, [::1] or localhost", endpoint)
	}
	return nil
}

// checkHomePath keeps a path inside the home it is joined to.
func checkHomePath(field, path string) error {
	if !filepath.IsLocal(path) || filepath.Clean(path) == "." || strings.Contains(path, "{{") {
		return fmt.Errorf("%s %q must be a path inside the home", field, path)
	}
	return nil
}
