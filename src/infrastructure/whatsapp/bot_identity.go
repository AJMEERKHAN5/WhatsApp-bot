package whatsapp

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed" // required for the go:embed directive below
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/types"
)

// defaultBotProfilePicture is used when no profile picture file exists at
// config.BotProfilePicture, so the bot has a picture even in deployments that
// mount an empty statics directory.
//
//go:embed assets/bot_profile.jpg
var defaultBotProfilePicture []byte

const botIdentityDelay = 10 * time.Second

// botIdentityMu serializes identity updates so overlapping connect events do
// not apply the same change twice.
var botIdentityMu sync.Mutex

// triggerBotIdentity applies the bot name and profile picture shortly after a
// device connects. It never blocks the event loop.
func triggerBotIdentity(ctx context.Context, client *whatsmeow.Client) {
	if client == nil || (!config.BotApplyName && !config.BotApplyProfilePicture) {
		return
	}

	go func(c *whatsmeow.Client) {
		defer func() {
			if r := recover(); r != nil {
				log.Errorf("Recovered from panic while applying bot identity: %v", r)
			}
		}()

		identityCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
		defer cancel()

		// Let the initial app-state sync settle before changing account settings.
		select {
		case <-time.After(botIdentityDelay):
		case <-identityCtx.Done():
			return
		}
		applyBotIdentity(identityCtx, c)
	}(client)
}

// applyBotIdentity makes the connected account present itself as the
// configured bot. Both steps are idempotent: the display name is only sent
// when it differs, and the picture only when its content changed since the last
// successful upload.
func applyBotIdentity(ctx context.Context, client *whatsmeow.Client) {
	if client == nil || client.Store == nil || client.Store.ID == nil {
		return
	}

	botIdentityMu.Lock()
	defer botIdentityMu.Unlock()

	if !client.IsConnected() || !client.IsLoggedIn() {
		return
	}

	if config.BotApplyName {
		applyBotName(ctx, client)
	}
	if config.BotApplyProfilePicture {
		applyBotProfilePicture(ctx, client)
	}
}

func applyBotName(ctx context.Context, client *whatsmeow.Client) {
	name := strings.TrimSpace(config.BotName)
	if name == "" || client.Store.PushName == name {
		return
	}
	if err := client.SendAppState(ctx, appstate.BuildSettingPushName(name)); err != nil {
		log.Warnf("Failed to set bot display name to %q: %v", name, err)
		return
	}
	log.Infof("Bot display name set to %q", name)
}

func applyBotProfilePicture(ctx context.Context, client *whatsmeow.Client) {
	raw, source := loadBotProfilePicture()
	if len(raw) == 0 {
		return
	}

	processed, err := utils.ProcessGroupPhotoReader(bytes.NewReader(raw))
	if err != nil {
		log.Warnf("Bot profile picture (%s) could not be processed: %v", source, err)
		return
	}
	photo := processed.Bytes()

	sum := sha256.Sum256(photo)
	digest := hex.EncodeToString(sum[:])
	markerPath := botIdentityMarkerPath(client)
	if previous, readErr := os.ReadFile(markerPath); readErr == nil && strings.TrimSpace(string(previous)) == digest {
		return
	}

	// An empty JID targets the logged-in account itself.
	if _, err := client.SetGroupPhoto(ctx, types.JID{}, photo); err != nil {
		log.Warnf("Failed to update the bot profile picture (%s): %v", source, err)
		return
	}

	if err := os.MkdirAll(filepath.Dir(markerPath), 0o755); err != nil {
		log.Warnf("Bot profile picture updated but its marker directory could not be created: %v", err)
		return
	}
	if err := os.WriteFile(markerPath, []byte(digest), 0o600); err != nil {
		log.Warnf("Bot profile picture updated but its marker could not be written: %v", err)
		return
	}
	log.Infof("Bot profile picture updated from %s", source)
}

// loadBotProfilePicture returns the configured picture file, or the embedded
// default when the file is missing or empty, together with a label for logs.
func loadBotProfilePicture() ([]byte, string) {
	if path := strings.TrimSpace(config.BotProfilePicture); path != "" {
		data, err := os.ReadFile(path)
		switch {
		case err == nil && len(data) > 0:
			return data, path
		case err != nil && !os.IsNotExist(err):
			log.Warnf("Could not read bot profile picture %s, using the embedded default: %v", path, err)
		}
	}
	return defaultBotProfilePicture, "embedded default picture"
}

// botIdentityMarkerPath is where the digest of the last uploaded picture is
// kept, one file per WhatsApp account.
func botIdentityMarkerPath(client *whatsmeow.Client) string {
	return filepath.Join(config.PathStorages, "bot_profile_"+client.Store.ID.User+".sha256")
}
