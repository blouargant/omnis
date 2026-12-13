// skills.go — a client of the MCP Skills extension
// (io.modelcontextprotocol/skills) over HTTP: skills/list and
// resources/read, on the same stateless call as the Events client.
package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	// SkillsExtension is the extension id declared in client capabilities.
	SkillsExtension = "io.modelcontextprotocol/skills"

	skillsMaxListPages = 20
	// skillsListMaxBody bounds a skills/list response.
	skillsListMaxBody = 8 << 20
	// SkillsMaxFileBytes is the largest file read accepted (decoded bytes).
	SkillsMaxFileBytes = 16 << 20
	// skillsReadMaxBody bounds a resources/read response: a 16 MiB blob is
	// about 21.4 MiB of base64, plus the JSON envelope.
	skillsReadMaxBody = 24 << 20
)

// ErrSkillsUnsupported: the server does not implement the Skills methods
// (JSON-RPC -32601).
var ErrSkillsUnsupported = errors.New("mcp: the server does not publish skills")

// SkillFile is one file of a published skill.
type SkillFile struct {
	URI    string `json:"uri"`
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

// ServerSkill is one skill a server publishes (skills/list). Dynamic skills
// have no fixed file list.
type ServerSkill struct {
	URI         string
	Frontmatter map[string]any
	Resources   []SkillFile
	Dynamic     bool
}

// ConfiguredHTTPServers returns the HTTP servers of c whose skills key is not
// explicitly false, sorted by name.
func ConfiguredHTTPServers(c *Config) []Server {
	var out []Server
	for _, s := range c.ServerList() {
		if s.TransportKind() == TransportHTTP && (s.Skills == nil || *s.Skills) {
			out = append(out, s)
		}
	}
	return out
}

func (p *Pool) skillsCall(ctx context.Context, server, owner, method, name string, params map[string]any, maxBody int) (json.RawMessage, error) {
	return p.statelessCall(ctx, server, owner, method, name, params, rpcOptions{
		maxBody: maxBody, extension: SkillsExtension, unsupported: ErrSkillsUnsupported,
	})
}

// ListSkills returns the skills server publishes, as seen by owner.
func (p *Pool) ListSkills(ctx context.Context, server, owner string) ([]ServerSkill, error) {
	var out []ServerSkill
	var cursor string
	for page := 0; ; page++ {
		if page == skillsMaxListPages {
			// A partial listing must not look complete: a caller pruning
			// what is not listed would delete skills that still exist.
			return nil, fmt.Errorf("mcp %s: skills/list: more than %d pages", server, skillsMaxListPages)
		}
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := p.skillsCall(ctx, server, owner, "skills/list", "", params, skillsListMaxBody)
		if err != nil {
			return nil, err
		}
		var res struct {
			Skills []struct {
				URI         string          `json:"uri"`
				Frontmatter map[string]any  `json:"frontmatter"`
				Resources   json.RawMessage `json:"resources"`
			} `json:"skills"`
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, fmt.Errorf("mcp %s: skills/list: invalid result: %w", server, err)
		}
		for _, s := range res.Skills {
			sk := ServerSkill{URI: s.URI, Frontmatter: s.Frontmatter}
			if len(s.Resources) > 0 && s.Resources[0] == '"' {
				var mode string
				_ = json.Unmarshal(s.Resources, &mode)
				sk.Dynamic = mode == "dynamic"
			} else if len(s.Resources) > 0 && string(s.Resources) != "null" {
				if err := json.Unmarshal(s.Resources, &sk.Resources); err != nil {
					return nil, fmt.Errorf("mcp %s: skills/list: invalid resources of %s: %w", server, s.URI, err)
				}
			}
			out = append(out, sk)
		}
		if res.NextCursor == "" {
			return out, nil
		}
		if res.NextCursor == cursor {
			return nil, fmt.Errorf("mcp %s: skills/list: the server repeated cursor %q", server, cursor)
		}
		cursor = res.NextCursor
	}
}

// ReadSkillFile reads one file (resources/read): the first content block,
// text as UTF-8 bytes or a base64 blob decoded.
func (p *Pool) ReadSkillFile(ctx context.Context, server, owner, uri string) ([]byte, error) {
	raw, err := p.skillsCall(ctx, server, owner, "resources/read", uri, map[string]any{"uri": uri}, skillsReadMaxBody)
	if err != nil {
		return nil, err
	}
	var res struct {
		Contents []struct {
			Text *string `json:"text"`
			Blob *string `json:"blob"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("mcp %s: resources/read: invalid result: %w", server, err)
	}
	if len(res.Contents) == 0 {
		return nil, fmt.Errorf("mcp %s: resources/read %s: no content", server, uri)
	}
	c := res.Contents[0]
	var data []byte
	switch {
	case c.Text != nil:
		data = []byte(*c.Text)
	case c.Blob != nil:
		data, err = base64.StdEncoding.DecodeString(*c.Blob)
		if err != nil {
			return nil, fmt.Errorf("mcp %s: resources/read %s: invalid blob: %w", server, uri, err)
		}
	default:
		return nil, fmt.Errorf("mcp %s: resources/read %s: content has neither text nor blob", server, uri)
	}
	if len(data) > SkillsMaxFileBytes {
		return nil, fmt.Errorf("mcp %s: resources/read %s: response too large (file of %d bytes, limit %d)", server, uri, len(data), SkillsMaxFileBytes)
	}
	return data, nil
}
