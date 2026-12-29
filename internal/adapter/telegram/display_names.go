package telegram

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

const (
	displayNameLifetime        = 10 * time.Minute
	displayNameFailureLifetime = time.Minute
	displayNameCleanupInterval = time.Minute
	displayNameLookupBudget    = time.Second
)

type displayNameEntry struct {
	name    string
	expires time.Time
}

type displayNameKey struct {
	groupID string
	userID  string
}

// displayNameCache stores presentation data only; authorization always performs its own checks.
type displayNameCache struct {
	mutex   sync.Mutex
	entries map[displayNameKey]displayNameEntry
	members chatMemberLookup
	now     func() time.Time
}

func newDisplayNameCache(members chatMemberLookup) *displayNameCache {
	return &displayNameCache{
		entries: make(map[displayNameKey]displayNameEntry),
		members: members,
		now:     time.Now,
	}
}

func (cache *displayNameCache) runCleanup(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cache.pruneExpired()
		}
	}
}

func (cache *displayNameCache) pruneExpired() {
	cache.mutex.Lock()
	defer cache.mutex.Unlock()

	now := cache.now()
	for key, entry := range cache.entries {
		if !now.Before(entry.expires) {
			delete(cache.entries, key)
		}
	}
}

func (cache *displayNameCache) clear() {
	cache.mutex.Lock()
	defer cache.mutex.Unlock()

	clear(cache.entries)
}

func (cache *displayNameCache) store(key displayNameKey, name string, lifetime time.Duration) {
	cache.mutex.Lock()
	defer cache.mutex.Unlock()

	cache.entries[key] = displayNameEntry{
		name:    name,
		expires: cache.now().Add(lifetime),
	}
}

func (cache *displayNameCache) resolve(ctx context.Context, group ChatGroup, userID string) string {
	key := displayNameKey{
		groupID: group.GroupID,
		userID:  userID,
	}

	cache.mutex.Lock()
	entry, exists := cache.entries[key]
	if exists && cache.now().Before(entry.expires) {
		cache.mutex.Unlock()
		return entry.name
	}

	delete(cache.entries, key)
	cache.mutex.Unlock()

	identifier, err := strconv.ParseInt(strings.TrimPrefix(userID, "telegram:"), 10, 64)
	if err != nil || identifier <= 0 || !strings.HasPrefix(userID, "telegram:") || cache.members == nil {
		return userID
	}

	if ctx.Err() != nil {
		return userID
	}

	lookupContext, cancel := context.WithTimeout(ctx, displayNameLookupBudget)
	defer cancel()

	member, err := cache.members.GetChatMember(lookupContext, &bot.GetChatMemberParams{
		ChatID: group.CurrentChatID,
		UserID: identifier,
	})
	if err != nil {
		if ctx.Err() == nil {
			cache.store(key, userID, displayNameFailureLifetime)
		}

		return userID
	}

	user := chatMemberUser(member)
	if user == nil || user.ID != identifier {
		cache.store(key, userID, displayNameFailureLifetime)
		return userID
	}

	name := strings.TrimSpace(strings.TrimSpace(user.FirstName) + " " + strings.TrimSpace(user.LastName))
	if user.Username != "" {
		if name != "" {
			name += " (@" + user.Username + ")"
		} else {
			name = "@" + user.Username
		}
	}

	if name == "" {
		cache.store(key, userID, displayNameFailureLifetime)
		return userID
	}

	cache.store(key, name, displayNameLifetime)

	return name
}

func chatMemberUser(member *models.ChatMember) *models.User {
	if member == nil {
		return nil
	}

	switch member.Type {
	case models.ChatMemberTypeOwner:
		if member.Owner != nil {
			return member.Owner.User
		}
	case models.ChatMemberTypeAdministrator:
		if member.Administrator != nil {
			return &member.Administrator.User
		}
	case models.ChatMemberTypeMember:
		if member.Member != nil {
			return member.Member.User
		}
	case models.ChatMemberTypeRestricted:
		if member.Restricted != nil {
			return member.Restricted.User
		}
	case models.ChatMemberTypeLeft:
		if member.Left != nil {
			return member.Left.User
		}
	case models.ChatMemberTypeBanned:
		if member.Banned != nil {
			return member.Banned.User
		}
	}

	return nil
}
