package credential

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	modelCacheTTL        = 5 * time.Minute
	modelListTimeout     = 5 * time.Second
	maxDiscoveredModels  = 200
	maxModelIDLen        = 128
	maxModelLabelLen     = 160
	maxModelDescLen      = 400
	maxModelEfforts      = 16
	maxModelEffortLength = 32
)

type modelCacheKey struct {
	client   string
	source   Source
	identity string
}

type modelCacheEntry struct {
	models  []Model
	expires time.Time
}

type modelCache struct {
	mu      sync.Mutex
	entries map[modelCacheKey]modelCacheEntry
}

func (c *modelCache) get(key modelCacheKey, now time.Time) ([]Model, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok || !now.Before(entry.expires) {
		return nil, false
	}
	return cloneModels(entry.models), true
}

func (c *modelCache) set(key modelCacheKey, models []Model, expires time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[modelCacheKey]modelCacheEntry)
	}
	c.entries[key] = modelCacheEntry{models: cloneModels(models), expires: expires}
}

func (c *modelCache) invalidate(client string, source Source) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.entries {
		if k.client == client && (source == "" || k.source == source) {
			delete(c.entries, k)
		}
	}
}

// InvalidateModels clears cached discovered models for client across all
// credential sources so subsequent readiness queries re-probe the active CLI.
func (r *Runtime) InvalidateModels(client string) {
	if r == nil {
		return
	}
	r.models.invalidate(client, "")
}

func (r *Runtime) listModels(ctx context.Context, client string, b Binding) []Model {
	mp, ok := r.clients[client].Provider.(ModelProvider)
	if !ok {
		return nil
	}
	m, err := r.material(client, b)
	if err != nil {
		return nil
	}
	key := modelCacheKey{client: client, source: m.Source, identity: modelIdentity(m)}
	now := time.Now()
	if cached, hit := r.models.get(key, now); hit {
		return cached
	}
	if m.Source == Account {
		if err := privateDir(m.Home); err != nil {
			return nil
		}
	} else {
		home, err := os.MkdirTemp(r.dir(client), ".models-*")
		if err != nil {
			return nil
		}
		defer func() { _ = os.RemoveAll(home) }()
		m.Home = home
	}
	probeCtx, cancel := context.WithTimeout(ctx, modelListTimeout)
	defer cancel()
	discovered, err := mp.Models(probeCtx, m)
	if err != nil {
		return nil
	}
	clean := sanitizeModels(discovered)
	if len(clean) == 0 {
		return nil
	}
	r.models.set(key, clean, now.Add(modelCacheTTL))
	return cloneModels(clean)
}

func modelIdentity(m Material) string {
	if m.Source == Account {
		return m.Home
	}
	sum := sha256.Sum256([]byte(m.Key))
	return hex.EncodeToString(sum[:])
}

func sanitizeModels(in []Model) []Model {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]Model, 0, min(len(in), maxDiscoveredModels))
	for _, raw := range in {
		m, ok := sanitizeModel(raw)
		if !ok {
			continue
		}
		if _, dup := seen[m.ID]; dup {
			continue
		}
		seen[m.ID] = struct{}{}
		out = append(out, m)
		if len(out) >= maxDiscoveredModels {
			break
		}
	}
	return out
}

func sanitizeModel(raw Model) (Model, bool) {
	id := strings.TrimSpace(raw.ID)
	if !validToken(id, maxModelIDLen) {
		return Model{}, false
	}
	display := sanitizeText(raw.DisplayName, maxModelLabelLen)
	if display == "" {
		display = id
	}
	desc := sanitizeText(raw.Description, maxModelDescLen)
	efforts := sanitizeEfforts(raw.Efforts)
	defaultEffort := strings.TrimSpace(raw.DefaultEffort)
	if !slices.Contains(efforts, defaultEffort) {
		defaultEffort = ""
	}
	return Model{
		ID:            id,
		DisplayName:   display,
		Description:   desc,
		Efforts:       efforts,
		DefaultEffort: defaultEffort,
	}, true
}

func sanitizeEfforts(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	var out []string
	for _, raw := range in {
		e := strings.TrimSpace(raw)
		if !validToken(e, maxModelEffortLength) || slices.Contains(out, e) {
			continue
		}
		out = append(out, e)
		if len(out) >= maxModelEfforts {
			break
		}
	}
	return out
}

func validToken(s string, maxLen int) bool {
	if s == "" || len(s) > maxLen || strings.HasPrefix(s, "-") {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r == 0x7f })
}

func sanitizeText(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	cleaned := strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return ' '
		}
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, s)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	if len(cleaned) <= maxLen {
		return cleaned
	}
	return strings.TrimSpace(cleaned[:maxLen])
}

func cloneModels(in []Model) []Model {
	if len(in) == 0 {
		return nil
	}
	out := make([]Model, len(in))
	for i, m := range in {
		m.Efforts = slices.Clone(m.Efforts)
		out[i] = m
	}
	return out
}
