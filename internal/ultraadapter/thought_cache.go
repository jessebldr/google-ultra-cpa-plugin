package ultraadapter

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	maxThoughtCacheEntries = 512
	maxThoughtEntryBytes   = 64 * 1024
	defaultThoughtTTL      = 30 * time.Minute
)

// CacheScope isolates cached thought signatures across distinct trusted CPA callers, conversation prefixes, accounts, generations, and models.
// Replay is disabled automatically whenever CallerScope is empty (no trusted caller identity).
type CacheScope struct {
	CallerScope      string
	SessionScope     string
	TurnPrefixDigest string
	AccountID        string
	GrantGeneration  uint64
	PhysicalModelID  string
}

type SignedThoughtBlock struct {
	Thinking  string
	Signature string
}

type thoughtCacheEntry struct {
	accountID  string
	generation uint64
	blocks     []SignedThoughtBlock
	digest     string
	tombstoned bool
	expiresAt  time.Time
	seq        uint64
}

type ThoughtReplayCache struct {
	mu      sync.Mutex
	ttl     time.Duration
	seq     uint64
	entries map[string]thoughtCacheEntry
}

func NewThoughtReplayCache(ttl time.Duration) *ThoughtReplayCache {
	if ttl <= 0 {
		ttl = defaultThoughtTTL
	}
	return &ThoughtReplayCache{
		ttl:     ttl,
		entries: make(map[string]thoughtCacheEntry),
	}
}

func (c *ThoughtReplayCache) Store(scope CacheScope, toolCallID, toolName string, args any, blocks []SignedThoughtBlock, now time.Time) {
	if c == nil || strings.TrimSpace(scope.CallerScope) == "" || scope.AccountID == "" || scope.PhysicalModelID == "" || toolCallID == "" || len(blocks) == 0 {
		return
	}
	totalBytes := 0
	hasSig := false
	cleanBlocks := make([]SignedThoughtBlock, 0, len(blocks))
	for _, b := range blocks {
		if b.Signature == "" || b.Signature == "skip_thought_signature_validator" {
			continue
		}
		hasSig = true
		totalBytes += len(b.Thinking) + len(b.Signature)
		cleanBlocks = append(cleanBlocks, b)
	}
	if !hasSig || totalBytes > maxThoughtEntryBytes {
		return
	}

	key := buildThoughtKey(scope, toolCallID, toolName, args)
	valDigest := hashBlocks(cleanBlocks)

	c.mu.Lock()
	defer c.mu.Unlock()

	c.pruneExpiredLocked(now)
	c.seq++

	if existing, ok := c.entries[key]; ok && existing.expiresAt.After(now) {
		if existing.tombstoned || existing.digest != valDigest {
			c.entries[key] = thoughtCacheEntry{
				accountID:  scope.AccountID,
				generation: scope.GrantGeneration,
				tombstoned: true,
				expiresAt:  now.Add(c.ttl),
				seq:        c.seq,
			}
			return
		}
	}

	if len(c.entries) >= maxThoughtCacheEntries {
		c.evictOldestLocked()
	}
	c.entries[key] = thoughtCacheEntry{
		accountID:  scope.AccountID,
		generation: scope.GrantGeneration,
		blocks:     cleanBlocks,
		digest:     valDigest,
		expiresAt:  now.Add(c.ttl),
		seq:        c.seq,
	}
}

func (c *ThoughtReplayCache) Lookup(scope CacheScope, toolCallID, toolName string, args any, now time.Time) []SignedThoughtBlock {
	if c == nil || strings.TrimSpace(scope.CallerScope) == "" || scope.AccountID == "" || scope.PhysicalModelID == "" || toolCallID == "" {
		return nil
	}
	key := buildThoughtKey(scope, toolCallID, toolName, args)

	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.entries[key]
	if !ok {
		return nil
	}
	if !entry.expiresAt.After(now) {
		delete(c.entries, key)
		return nil
	}
	if entry.tombstoned || entry.generation != scope.GrantGeneration {
		return nil
	}
	out := make([]SignedThoughtBlock, len(entry.blocks))
	copy(out, entry.blocks)
	return out
}

func (c *ThoughtReplayCache) InvalidateAccount(accountID string) {
	if c == nil || accountID == "" {
		return
	}
	c.mu.Lock()
	for k, v := range c.entries {
		if v.accountID == accountID {
			delete(c.entries, k)
		}
	}
	c.mu.Unlock()
}

func (c *ThoughtReplayCache) pruneExpiredLocked(now time.Time) {
	for k, v := range c.entries {
		if !v.expiresAt.After(now) {
			delete(c.entries, k)
		}
	}
}

func (c *ThoughtReplayCache) evictOldestLocked() {
	var oldestKey string
	var oldestSeq uint64
	for k, v := range c.entries {
		if oldestKey == "" || v.seq < oldestSeq {
			oldestKey = k
			oldestSeq = v.seq
		}
	}
	if oldestKey != "" {
		delete(c.entries, oldestKey)
	}
}

func buildThoughtKey(scope CacheScope, toolCallID, toolName string, args any) string {
	canonicalArgs, _ := json.Marshal(args)
	raw := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%d\x00%s\x00%s\x00%s\x00%s",
		scope.CallerScope,
		scope.SessionScope,
		scope.TurnPrefixDigest,
		scope.AccountID,
		scope.GrantGeneration,
		scope.PhysicalModelID,
		toolCallID,
		toolName,
		string(canonicalArgs),
	)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func hashBlocks(blocks []SignedThoughtBlock) string {
	h := sha256.New()
	for _, b := range blocks {
		_, _ = h.Write([]byte(b.Thinking))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(b.Signature))
		_, _ = h.Write([]byte{1})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func computeTurnPrefixDigest(systemPrompt string, priorMessages []map[string]any) string {
	h := sha256.New()
	_, _ = h.Write([]byte(systemPrompt))
	_, _ = h.Write([]byte{0})
	for _, m := range priorMessages {
		role, _ := m["role"].(string)
		_, _ = h.Write([]byte(role))
		_, _ = h.Write([]byte{':'})
		switch role {
		case "toolResult":
			id, _ := m["toolCallId"].(string)
			name, _ := m["toolName"].(string)
			_, _ = h.Write([]byte(id + ":" + name + ":"))
		}
		rawContent, _ := json.Marshal(m["content"])
		_, _ = h.Write(rawContent)
		_, _ = h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))[:24]
}
