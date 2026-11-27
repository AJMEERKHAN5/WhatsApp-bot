package whatsapp

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

const (
	moderationReasonLink  = "link"
	moderationReasonFlood = "flood"

	groupAdminCacheTTL    = 2 * time.Minute
	moderationTimeout     = 45 * time.Second
	warningMemory         = 24 * time.Hour
	moderationTrackerSize = 5000
)

var (
	// inviteLinkPattern matches WhatsApp group and channel invite links.
	inviteLinkPattern = regexp.MustCompile(`(?i)\b(chat\.whatsapp\.com|whatsapp\.com/channel)/[a-z0-9_-]{8,}`)
	// anyLinkPattern matches explicit web links.
	anyLinkPattern = regexp.MustCompile(`(?i)(https?://|www\.)\S+`)
)

// groupAdminSnapshot is a short-lived view of who administers a group.
type groupAdminSnapshot struct {
	admins     map[string]bool // user parts of every known identifier of each admin
	botIsAdmin bool
	expires    time.Time
}

type warningEntry struct {
	count int
	last  time.Time
}

var (
	groupAdminMu    sync.Mutex
	groupAdminCache = make(map[string]groupAdminSnapshot)

	warningsMu sync.Mutex
	warnings   = make(map[string]warningEntry)

	floodMu  sync.Mutex
	floodLog = make(map[string][]time.Time)
)

// handleGroupModeration applies the automatic group rules to one incoming group
// message: invite links are removed, message floods are warned about, and a
// member who collects too many warnings is removed. Admins are never moderated
// and the bot acts only in groups where it is an admin. It is meant to run in
// its own goroutine.
func handleGroupModeration(ctx context.Context, evt *events.Message, chatStorageRepo domainChatStorage.IChatStorageRepository, client *whatsmeow.Client) {
	defer func() {
		if r := recover(); r != nil {
			log.Errorf("Recovered from panic during group moderation: %v", r)
		}
	}()

	if !config.GroupModerationEnabled || evt == nil || evt.Message == nil {
		return
	}
	if client == nil || client.Store == nil || client.Store.ID == nil {
		return
	}
	if !evt.Info.IsGroup || evt.Info.IsFromMe {
		return
	}

	groupJID := evt.Info.Chat.ToNonAD()
	if !jidAllowed(config.GroupModerationGroups, groupJID) {
		return
	}
	sender := evt.Info.Sender.ToNonAD()
	if sender.IsEmpty() || isOwnAccount(ctx, client, sender) {
		return
	}

	reason := ""
	if containsBlockedLink(moderationText(evt.Message)) {
		reason = moderationReasonLink
	} else if recordFloodAndCheck(groupJID, sender) {
		reason = moderationReasonFlood
	}
	if reason == "" {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, moderationTimeout)
	defer cancel()

	snapshot, err := loadGroupAdmins(ctx, client, groupJID)
	if err != nil {
		log.Debugf("Moderation: could not load admins of %s: %v", groupJID, err)
		return
	}
	if !snapshot.botIsAdmin {
		log.Debugf("Moderation: bot is not an admin of %s, skipping", groupJID)
		return
	}
	if isGroupAdmin(ctx, client, snapshot, sender) {
		return
	}

	senderPN := NormalizeJIDFromLID(ctx, sender, client).ToNonAD()

	if reason == moderationReasonLink {
		// BuildRevoke needs the phone-number form of the sender for admin revokes.
		if _, err := client.SendMessage(ctx, groupJID, client.BuildRevoke(groupJID, senderPN, evt.Info.ID)); err != nil {
			log.Warnf("Moderation: failed to delete message %s in %s: %v", evt.Info.ID, groupJID, err)
		}
	}

	maxWarnings := config.GroupModerationMaxWarnings
	if maxWarnings < 1 {
		maxWarnings = 1
	}
	count := addWarning(groupJID, sender)
	mention := "@" + sender.User
	mentions := []string{sender.String()}

	if count >= maxWarnings {
		clearWarnings(groupJID, sender)
		if err := removeGroupMember(ctx, client, groupJID, sender, senderPN); err != nil {
			log.Warnf("Moderation: failed to remove %s from %s: %v", sender, groupJID, err)
			return
		}
		text := fmt.Sprintf("🚫 %s has been removed from the group after %d warnings.", mention, maxWarnings)
		if err := sendBotText(ctx, client, chatStorageRepo, groupJID, text, mentions); err != nil {
			log.Warnf("Moderation: failed to announce removal in %s: %v", groupJID, err)
		}
		return
	}

	var text string
	if reason == moderationReasonLink {
		text = fmt.Sprintf("⚠️ %s, links to other groups and channels are not allowed here. Warning %d/%d.", mention, count, maxWarnings)
		if config.GroupModerationBlockAllLinks {
			text = fmt.Sprintf("⚠️ %s, links are not allowed in this group. Warning %d/%d.", mention, count, maxWarnings)
		}
	} else {
		text = fmt.Sprintf("⚠️ %s, please slow down. You are sending messages too fast. Warning %d/%d.", mention, count, maxWarnings)
	}
	if err := sendBotText(ctx, client, chatStorageRepo, groupJID, text, mentions); err != nil {
		log.Warnf("Moderation: failed to send warning in %s: %v", groupJID, err)
	}
}

// moderationText collects every piece of user-written text in a message:
// the body and the captions of media messages.
func moderationText(msg *waE2E.Message) string {
	inner := utils.UnwrapMessage(msg)
	if inner == nil {
		return ""
	}

	var parts []string
	if text := inner.GetConversation(); text != "" {
		parts = append(parts, text)
	}
	if ext := inner.GetExtendedTextMessage(); ext != nil && ext.GetText() != "" {
		parts = append(parts, ext.GetText())
	}
	if img := inner.GetImageMessage(); img != nil && img.GetCaption() != "" {
		parts = append(parts, img.GetCaption())
	}
	if vid := inner.GetVideoMessage(); vid != nil && vid.GetCaption() != "" {
		parts = append(parts, vid.GetCaption())
	}
	if doc := inner.GetDocumentMessage(); doc != nil && doc.GetCaption() != "" {
		parts = append(parts, doc.GetCaption())
	}
	return strings.Join(parts, "\n")
}

// containsBlockedLink applies the configured link rules to message text.
func containsBlockedLink(text string) bool {
	if text == "" {
		return false
	}
	if config.GroupModerationBlockAllLinks && anyLinkPattern.MatchString(text) {
		return true
	}
	return config.GroupModerationBlockInviteLinks && inviteLinkPattern.MatchString(text)
}

// recordFloodAndCheck records one message from member and reports whether the
// member exceeded the flood limit. The counter resets after a hit so a single
// burst produces a single warning.
func recordFloodAndCheck(group, member types.JID) bool {
	limit := config.GroupModerationFloodLimit
	window := config.GroupModerationFloodWindow
	if limit <= 0 || window <= 0 {
		return false
	}

	key := group.ToNonAD().String() + "|" + member.ToNonAD().User
	now := time.Now()

	floodMu.Lock()
	defer floodMu.Unlock()

	if len(floodLog) > moderationTrackerSize {
		for k, times := range floodLog {
			if len(times) == 0 || now.Sub(times[len(times)-1]) > window {
				delete(floodLog, k)
			}
		}
	}

	recent := make([]time.Time, 0, len(floodLog[key])+1)
	for _, at := range floodLog[key] {
		if now.Sub(at) <= window {
			recent = append(recent, at)
		}
	}
	recent = append(recent, now)

	if len(recent) > limit {
		delete(floodLog, key)
		return true
	}
	floodLog[key] = recent
	return false
}

// addWarning adds a warning for member and returns the running total. Warnings
// older than warningMemory are forgotten.
func addWarning(group, member types.JID) int {
	key := group.ToNonAD().String() + "|" + member.ToNonAD().User
	now := time.Now()

	warningsMu.Lock()
	defer warningsMu.Unlock()

	if len(warnings) > moderationTrackerSize {
		for k, entry := range warnings {
			if now.Sub(entry.last) > warningMemory {
				delete(warnings, k)
			}
		}
	}

	entry := warnings[key]
	if now.Sub(entry.last) > warningMemory {
		entry.count = 0
	}
	entry.count++
	entry.last = now
	warnings[key] = entry
	return entry.count
}

func clearWarnings(group, member types.JID) {
	key := group.ToNonAD().String() + "|" + member.ToNonAD().User
	warningsMu.Lock()
	delete(warnings, key)
	warningsMu.Unlock()
}

// removeGroupMember removes a member, trying the identifier from the message
// first and the phone-number form second.
func removeGroupMember(ctx context.Context, client *whatsmeow.Client, group, member, memberPN types.JID) error {
	_, err := client.UpdateGroupParticipants(ctx, group, []types.JID{member}, whatsmeow.ParticipantChangeRemove)
	if err == nil {
		return nil
	}
	if memberPN.IsEmpty() || memberPN == member {
		return err
	}
	_, retryErr := client.UpdateGroupParticipants(ctx, group, []types.JID{memberPN}, whatsmeow.ParticipantChangeRemove)
	if retryErr == nil {
		return nil
	}
	return err
}

func groupAdminCacheKey(client *whatsmeow.Client, group types.JID) string {
	return client.Store.ID.ToNonAD().User + "|" + group.ToNonAD().String()
}

// loadGroupAdmins returns the group's admins, cached for a short time because
// moderation looks them up on every violation.
func loadGroupAdmins(ctx context.Context, client *whatsmeow.Client, group types.JID) (groupAdminSnapshot, error) {
	key := groupAdminCacheKey(client, group)
	now := time.Now()

	groupAdminMu.Lock()
	cached, ok := groupAdminCache[key]
	groupAdminMu.Unlock()
	if ok && now.Before(cached.expires) {
		return cached, nil
	}

	info, err := client.GetGroupInfo(ctx, group)
	if err != nil {
		return groupAdminSnapshot{}, err
	}
	if info == nil {
		return groupAdminSnapshot{}, fmt.Errorf("group info for %s is empty", group)
	}

	snapshot := groupAdminSnapshot{
		admins:  make(map[string]bool),
		expires: now.Add(groupAdminCacheTTL),
	}
	for _, participant := range info.Participants {
		if !participant.IsAdmin && !participant.IsSuperAdmin {
			continue
		}
		for _, candidate := range []types.JID{
			participant.JID,
			participant.LID,
			participant.PhoneNumber,
			NormalizeJIDFromLID(ctx, participant.JID, client),
		} {
			if !candidate.IsEmpty() {
				snapshot.admins[candidate.ToNonAD().User] = true
			}
		}
	}
	snapshot.botIsAdmin = snapshot.admins[client.Store.ID.ToNonAD().User]

	groupAdminMu.Lock()
	groupAdminCache[key] = snapshot
	groupAdminMu.Unlock()
	return snapshot, nil
}

// isGroupAdmin reports whether sender is one of the snapshot's admins.
func isGroupAdmin(ctx context.Context, client *whatsmeow.Client, snapshot groupAdminSnapshot, sender types.JID) bool {
	if snapshot.admins[sender.ToNonAD().User] {
		return true
	}
	return snapshot.admins[NormalizeJIDFromLID(ctx, sender, client).ToNonAD().User]
}

// invalidateGroupAdminCache forgets cached admin lists of a group, used when
// its admins change so moderation never acts on stale roles.
func invalidateGroupAdminCache(group types.JID) {
	suffix := "|" + group.ToNonAD().String()
	groupAdminMu.Lock()
	defer groupAdminMu.Unlock()
	for key := range groupAdminCache {
		if strings.HasSuffix(key, suffix) {
			delete(groupAdminCache, key)
		}
	}
}
