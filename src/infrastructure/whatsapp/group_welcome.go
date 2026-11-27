package whatsapp

import (
	"bytes"
	"context"
	"image"
	"strings"
	"sync"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

const (
	welcomeDedupeWindow = 10 * time.Minute
	welcomeMemberGap    = 2 * time.Second
	welcomeTimeout      = 90 * time.Second
)

var (
	welcomeSeenMu sync.Mutex
	welcomeSeen   = make(map[string]time.Time)
)

// markWelcomed records that a member is being welcomed and reports whether the
// caller should go ahead. WhatsApp can deliver the same join more than once,
// so a member is welcomed at most once per dedupe window.
func markWelcomed(group, member types.JID) bool {
	key := group.ToNonAD().String() + "|" + member.ToNonAD().User
	now := time.Now()

	welcomeSeenMu.Lock()
	defer welcomeSeenMu.Unlock()

	for k, at := range welcomeSeen {
		if now.Sub(at) > welcomeDedupeWindow {
			delete(welcomeSeen, k)
		}
	}
	if _, duplicate := welcomeSeen[key]; duplicate {
		return false
	}
	welcomeSeen[key] = now
	return true
}

// handleGroupWelcome sends a personalized welcome card for every member that
// joined the group. It is meant to run in its own goroutine.
func handleGroupWelcome(ctx context.Context, evt *events.GroupInfo, client *whatsmeow.Client) {
	defer func() {
		if r := recover(); r != nil {
			log.Errorf("Recovered from panic while welcoming new members: %v", r)
		}
	}()

	if !config.GroupWelcomeEnabled || evt == nil || len(evt.Join) == 0 {
		return
	}
	if client == nil || client.Store == nil || client.Store.ID == nil {
		return
	}

	groupJID := evt.JID.ToNonAD()
	if !jidAllowed(config.GroupWelcomeGroups, groupJID) {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, welcomeTimeout)
	defer cancel()

	var repo domainChatStorage.IChatStorageRepository
	if instance, ok := DeviceFromContext(ctx); ok && instance != nil {
		repo = instance.GetChatStorage()
	}

	groupName := "this group"
	memberCount := 0
	info, err := client.GetGroupInfo(ctx, groupJID)
	if err != nil {
		log.Debugf("Welcome card: could not load group info for %s: %v", groupJID, err)
	} else if info != nil {
		if name := strings.TrimSpace(info.GroupName.Name); name != "" {
			groupName = name
		}
		memberCount = len(info.Participants)
	}

	first := true
	for _, joined := range evt.Join {
		if isOwnAccount(ctx, client, joined) || !markWelcomed(groupJID, joined) {
			continue
		}
		if !first {
			select {
			case <-time.After(welcomeMemberGap):
			case <-ctx.Done():
				return
			}
		}
		first = false

		if err := sendWelcomeCard(ctx, client, repo, groupJID, joined, groupName, memberCount); err != nil {
			log.Warnf("Failed to welcome %s in group %s: %v", joined, groupJID, err)
		}
	}
}

// sendWelcomeCard renders and sends the card for one member. When the card
// cannot be built or uploaded, the same greeting is sent as plain text.
func sendWelcomeCard(ctx context.Context, client *whatsmeow.Client, repo domainChatStorage.IChatStorageRepository, group, member types.JID, groupName string, memberCount int) error {
	label, phone := resolveMemberLabel(ctx, client, member)
	cardName := label
	if cardName == "" {
		cardName = phone
	}
	if cardName == "" {
		cardName = "New Member"
	}

	mention := "@" + member.User
	caption := buildWelcomeCaption(config.GroupWelcomeCaption, mention, groupName, botDisplayName())
	mentions := []string{member.String()}

	card, err := renderWelcomeCard(welcomeCardData{
		Name:        cardName,
		GroupName:   groupName,
		BotName:     botDisplayName(),
		MemberCount: memberCount,
		Avatar:      fetchProfileImage(ctx, client, NormalizeJIDFromLID(ctx, member, client), member),
	})
	if err == nil {
		err = sendBotImage(ctx, client, repo, group, card, caption, mentions)
		if err == nil {
			return nil
		}
		log.Warnf("Welcome card upload failed for %s, falling back to text: %v", member, err)
	} else {
		log.Warnf("Welcome card rendering failed for %s, falling back to text: %v", member, err)
	}

	return sendBotText(ctx, client, repo, group, caption, mentions)
}

// buildWelcomeCaption fills the caption template. A literal "\n" in the
// template becomes a line break so it can be set from a single-line env value.
func buildWelcomeCaption(template, mention, group, bot string) string {
	template = strings.ReplaceAll(template, `\n`, "\n")
	return strings.NewReplacer(
		"{mention}", mention,
		"{group}", group,
		"{bot}", bot,
	).Replace(template)
}

// resolveMemberLabel returns the best display name known for a member (empty
// when none is known) and the member's phone number in "+<digits>" form (empty
// when the number cannot be resolved from a LID).
func resolveMemberLabel(ctx context.Context, client *whatsmeow.Client, member types.JID) (name string, phone string) {
	normalized := NormalizeJIDFromLID(ctx, member, client).ToNonAD()
	if normalized.Server == types.DefaultUserServer {
		phone = "+" + normalized.User
	}

	if client == nil || client.Store == nil || client.Store.Contacts == nil {
		return "", phone
	}
	for _, candidate := range []types.JID{normalized, member.ToNonAD()} {
		contact, err := client.Store.Contacts.GetContact(ctx, candidate)
		if err != nil {
			continue
		}
		if display := strings.TrimSpace(PreferredContactDisplayName(contact, "")); display != "" {
			return display, phone
		}
	}
	return "", phone
}

// fetchProfileImage downloads the first available profile picture among the
// given JIDs. It returns nil when none can be fetched (no picture, privacy
// settings, or a download problem), in which case the card shows an initial.
func fetchProfileImage(ctx context.Context, client *whatsmeow.Client, jids ...types.JID) image.Image {
	seen := make(map[string]bool, len(jids))
	for _, jid := range jids {
		jid = jid.ToNonAD()
		if jid.IsEmpty() || seen[jid.String()] {
			continue
		}
		seen[jid.String()] = true

		info, err := client.GetProfilePictureInfo(ctx, jid, &whatsmeow.GetProfilePictureParams{})
		if err != nil || info == nil || info.URL == "" {
			continue
		}
		data, _, err := utils.DownloadImageFromURL(ctx, info.URL)
		if err != nil {
			log.Debugf("Welcome card: profile picture download failed for %s: %v", jid, err)
			continue
		}
		decoded, _, err := utils.DecodeImageWithinBudget(bytes.NewReader(data))
		if err != nil {
			log.Debugf("Welcome card: profile picture of %s could not be decoded: %v", jid, err)
			continue
		}
		return decoded
	}
	return nil
}
