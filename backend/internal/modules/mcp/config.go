// Package mcp is the client for Model Context Protocol servers. It connects to
// the servers listed in mcp.json, discovers their tools and exposes the
// allowed ones through the shared ToolRegistry as `<server>__<tool>`.
package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"time"

	"boilerplate/internal/shared/perm"
)

const (
	PermRead    = "mcp:read"
	PermExecute = "mcp:execute"

	TransportStdio = "stdio"
	TransportHTTP  = "http"

	// Separator between server and tool in registry names.
	Separator = "__"
)

var Permissions = []perm.Def{
	{Name: PermRead, Description: "View MCP servers and their tools"},
	{Name: PermExecute, Description: "Call MCP tools directly through the API"},
}

// ServerConfig is one entry of mcp.json.
type ServerConfig struct {
	Name      string            `json:"name"`
	Transport string            `json:"transport"` // stdio | http (streamable HTTP)
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"` // values may reference ${VARS} of the API process
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	// AllowedTools is a whitelist. Empty means no tool may be executed.
	AllowedTools   []string `json:"allowedTools"`
	TimeoutSeconds int      `json:"timeoutSeconds,omitempty"`
	// Permission a user needs to use this server's tools (default mcp:execute).
	Permission string `json:"permission,omitempty"`
	Disabled   bool   `json:"disabled,omitempty"`
	// Comment is ignored; JSON has no comments, so examples carry a note here.
	Comment string `json:"_comment,omitempty"`
}

func (c ServerConfig) Timeout() time.Duration {
	if c.TimeoutSeconds <= 0 {
		return 15 * time.Second
	}
	return time.Duration(c.TimeoutSeconds) * time.Second
}

func (c ServerConfig) allows(tool string) bool {
	for _, t := range c.AllowedTools {
		if t == tool {
			return true
		}
	}
	return false
}

type File struct {
	Servers []ServerConfig `json:"servers"`
}

var serverNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,23}$`)

// Load reads and validates mcp.json. A missing path means "no MCP servers".
func Load(path string) ([]ServerConfig, error) {
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return Parse(raw)
}

func Parse(raw []byte) ([]ServerConfig, error) {
	var f File
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("mcp config: invalid JSON: %w", err)
	}
	seen := map[string]bool{}
	for i := range f.Servers {
		s := &f.Servers[i]
		if !serverNameRe.MatchString(s.Name) {
			return nil, fmt.Errorf("mcp config: server %d: name %q must match %s", i, s.Name, serverNameRe)
		}
		if seen[s.Name] {
			return nil, fmt.Errorf("mcp config: duplicate server name %q", s.Name)
		}
		seen[s.Name] = true
		switch s.Transport {
		case TransportStdio:
			if s.Command == "" {
				return nil, fmt.Errorf("mcp config: server %q: stdio transport needs \"command\"", s.Name)
			}
		case TransportHTTP:
			if s.URL == "" {
				return nil, fmt.Errorf("mcp config: server %q: http transport needs \"url\"", s.Name)
			}
		default:
			return nil, fmt.Errorf("mcp config: server %q: transport must be \"stdio\" or \"http\"", s.Name)
		}
		if s.Permission == "" {
			s.Permission = PermExecute
		}
		for k, v := range s.Env {
			s.Env[k] = os.ExpandEnv(v)
		}
		for k, v := range s.Headers {
			s.Headers[k] = os.ExpandEnv(v)
		}
	}
	return f.Servers, nil
}
