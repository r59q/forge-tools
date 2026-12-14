package native

import (
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgerest"
)

// Client manages native environments through its sources. It is safe for
// concurrent use when the supplied sessions are. It holds no caches or
// forge credentials.
type Client struct {
	sources []Source
	byID    map[string]Source
}

// New validates sources. An empty client is valid. GitLab and Forgejo
// sources are accepted but support no actions yet; see Capabilities.
func New(sources ...Source) (*Client, error) {
	c := &Client{byID: map[string]Source{}}
	for _, s := range sources {
		if err := c.add(s); err != nil {
			return nil, err
		}
	}

	return c, nil
}

func (c *Client) add(s Source) error {
	if strings.TrimSpace(s.ID) == "" || s.Session == nil || s.Session.Client == nil {
		return ErrInvalid
	}
	if _, found := c.byID[s.ID]; found {
		return ErrInvalid
	}

	switch s.Session.Kind {
	case forgeauth.GitHub, forgeauth.GitLab, forgeauth.Forgejo:
	default:
		return ErrUnsupported
	}

	c.byID[s.ID] = s
	c.sources = append(c.sources, s)

	return nil
}

// Sources lists source IDs, forge kinds and native capabilities.
func (c *Client) Sources() []SourceInfo {
	out := make([]SourceInfo, 0, len(c.sources))
	for _, s := range c.sources {
		out = append(out, SourceInfo{
			ID:           s.ID,
			Kind:         s.Session.Kind,
			Capabilities: capabilities(s.Session.Kind),
		})
	}

	return out
}

// capabilities reports the implemented actions for a forge kind. Only
// GitHub is implemented. GitHub has no native stop or restart.
func capabilities(kind forgeauth.Kind) Capabilities {
	if kind != forgeauth.GitHub {
		return Capabilities{}
	}

	return Capabilities{List: true, Get: true, Create: true, Delete: true}
}

// resolve checks r and returns its GitHub source and repository API path.
// Valid requests for other forges fail with ErrUnsupported.
func (c *Client) resolve(r RepositoryRef) (Source, string, error) {
	path, ok := forgerest.CleanPath(r.Repository)
	if !ok || r.Source == "" {
		return Source{}, "", ErrInvalid
	}

	s, ok := c.byID[r.Source]
	if !ok {
		return Source{}, "", ErrUnknownSource
	}
	if s.Session.Kind != forgeauth.GitHub {
		return Source{}, "", ErrUnsupported
	}

	parts := strings.Split(path, "/")
	if len(parts) != 2 {
		return Source{}, "", ErrInvalid
	}

	return s, "/repos/" + url.PathEscape(parts[0]) + "/" + url.PathEscape(parts[1]), nil
}

// resolveRef checks r and returns its source and environment API path.
func (c *Client) resolveRef(r Ref) (Source, string, error) {
	if !validName(r.Name) {
		return Source{}, "", ErrInvalid
	}

	s, base, err := c.resolve(r.RepositoryRef)
	if err != nil {
		return Source{}, "", err
	}

	return s, base + "/environments/" + url.PathEscape(r.Name), nil
}

// validName accepts printable UTF-8 names without surrounding space.
// "." and ".." are refused, since escaping leaves them as path segments.
func validName(name string) bool {
	tooLong := len(name) > MaxNameLength
	padded := strings.TrimSpace(name) != name
	dots := name == "." || name == ".."
	if name == "" || tooLong || padded || dots || !utf8.ValidString(name) {
		return false
	}

	return !strings.ContainsFunc(name, unicode.IsControl)
}
