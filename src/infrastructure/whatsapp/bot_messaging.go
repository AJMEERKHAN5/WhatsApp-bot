package whatsapp

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/disintegration/imaging"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// jidAllowed reports whether jid is covered by an optional allow-list of JIDs.
// An empty list allows every JID. Entries may be written with or without the
// "@g.us" suffix.
func jidAllowed(allowList []string, jid types.JID) bool {
	if len(allowList) == 0 {
		return true
	}
	target := jid.ToNonAD().String()
	for _, entry := range allowList {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if !strings.Contains(entry, "@") {
			entry += "@" + types.GroupServer
		}
		if strings.EqualFold(entry, target) {
			return true
		}
	}
	return false
}

// isOwnAccount reports whether jid belongs to the account behind client.
func isOwnAccount(ctx context.Context, client *whatsmeow.Client, jid types.JID) bool {
	if client == nil || client.Store == nil || client.Store.ID == nil {
		return false
	}
	own := client.Store.ID.ToNonAD()
	if jid.ToNonAD() == own {
		return true
	}
	return NormalizeJIDFromLID(ctx, jid, client).ToNonAD() == own
}

// sendBotText sends a text message from the bot account and records it in chat
// storage. A non-empty mentions slice turns the text into a mention message;
// the text must then contain "@<user>" for each mentioned JID.
func sendBotText(ctx context.Context, client *whatsmeow.Client, repo domainChatStorage.IChatStorageRepository, chat types.JID, text string, mentions []string) error {
	if client == nil {
		return fmt.Errorf("whatsapp client is nil")
	}

	msg := &waE2E.Message{}
	if len(mentions) > 0 {
		msg.ExtendedTextMessage = &waE2E.ExtendedTextMessage{
			Text:        proto.String(text),
			ContextInfo: &waE2E.ContextInfo{MentionedJID: mentions},
		}
	} else {
		msg.Conversation = proto.String(text)
	}

	response, err := client.SendMessage(ctx, chat, msg)
	if err != nil {
		return err
	}
	recordBotMessage(ctx, repo, client, chat, response, text)
	return nil
}

// sendBotImage uploads a JPEG image and sends it with a caption from the bot
// account, mentioning the given JIDs, and records it in chat storage.
func sendBotImage(ctx context.Context, client *whatsmeow.Client, repo domainChatStorage.IChatStorageRepository, chat types.JID, jpegData []byte, caption string, mentions []string) error {
	if client == nil {
		return fmt.Errorf("whatsapp client is nil")
	}

	uploaded, err := client.Upload(ctx, jpegData, whatsmeow.MediaImage)
	if err != nil {
		return fmt.Errorf("failed to upload image: %w", err)
	}

	imageMessage := &waE2E.ImageMessage{
		Caption:       proto.String(caption),
		URL:           proto.String(uploaded.URL),
		DirectPath:    proto.String(uploaded.DirectPath),
		MediaKey:      uploaded.MediaKey,
		Mimetype:      proto.String("image/jpeg"),
		FileEncSHA256: uploaded.FileEncSHA256,
		FileSHA256:    uploaded.FileSHA256,
		FileLength:    proto.Uint64(uint64(len(jpegData))),
	}
	if cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(jpegData)); cfgErr == nil {
		imageMessage.Width = proto.Uint32(uint32(cfg.Width))
		imageMessage.Height = proto.Uint32(uint32(cfg.Height))
	}
	if thumbnail := buildJPEGThumbnail(jpegData); len(thumbnail) > 0 {
		imageMessage.JPEGThumbnail = thumbnail
	}
	if len(mentions) > 0 {
		imageMessage.ContextInfo = &waE2E.ContextInfo{MentionedJID: mentions}
	}

	response, err := client.SendMessage(ctx, chat, &waE2E.Message{ImageMessage: imageMessage})
	if err != nil {
		return err
	}
	recordBotMessage(ctx, repo, client, chat, response, caption)
	return nil
}

// buildJPEGThumbnail returns a small JPEG preview for an image message, or nil
// when the image cannot be decoded.
func buildJPEGThumbnail(jpegData []byte) []byte {
	decoded, err := imaging.Decode(bytes.NewReader(jpegData))
	if err != nil {
		return nil
	}
	thumb := imaging.Resize(decoded, 100, 0, imaging.Lanczos)
	var buf bytes.Buffer
	if err := imaging.Encode(&buf, thumb, imaging.JPEG, imaging.JPEGQuality(70)); err != nil {
		return nil
	}
	return buf.Bytes()
}

// recordBotMessage stores a message sent by the bot so it shows up in chat
// history. Storage failures are logged and never fail the send.
func recordBotMessage(ctx context.Context, repo domainChatStorage.IChatStorageRepository, client *whatsmeow.Client, chat types.JID, response whatsmeow.SendResponse, content string) {
	if repo == nil {
		return
	}
	if err := repo.StoreSentMessageWithContext(
		ctx,
		response.ID,
		OwnSenderJID(client),
		chat.String(),
		content,
		response.Timestamp,
		nil,
	); err != nil {
		log.Errorf("Failed to store bot message %s in chat storage: %v", response.ID, err)
	}
}

// botDisplayName returns the configured bot name, falling back to a neutral
// label when it is blank.
func botDisplayName() string {
	if name := strings.TrimSpace(config.BotName); name != "" {
		return name
	}
	return "WhatsApp Bot"
}
