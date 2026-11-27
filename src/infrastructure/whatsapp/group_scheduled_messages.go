package whatsapp

import (
	"context"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
)

const groupScheduleCheckInterval = time.Minute

// defaultScheduledMessages are used when no message file exists. They mix
// introductions, reminders and conversation starters to keep a group active.
var defaultScheduledMessages = []string{
	"👋 Hello everyone! I'm *{bot}*, the assistant of *{group}*. I welcome new members, keep the chat tidy and share useful reminders here.",
	"📌 *Friendly reminder*\nPlease be respectful, avoid spam and do not share invite links to other groups. Admins may remove messages that break these rules.",
	"💬 *Let's keep the conversation going!*\nShare something you learned today, ask a question, or tell the group what you are working on.",
	"🌟 *New here?*\nSay hi and tell us a little about yourself: your name, where you are from and what brings you to *{group}*.",
	"🛡️ *Stay safe online*\nNever share OTP codes, passwords or banking details with anyone, even if they claim to be an admin.",
	"ℹ️ *About this group*\n*{group}* is looked after by *{bot}*. The bot greets new members with a welcome card and warns about spam and unwanted links.",
}

// groupMessageScheduler sends one informational message to every group of each
// connected device once per interval.
type groupMessageScheduler struct {
	manager  *DeviceManager
	interval time.Duration

	mu      sync.Mutex
	nextAt  map[string]time.Time
	round   map[string]int
	running map[string]bool
}

// StartGroupScheduledMessages starts the process-wide scheduler for periodic
// group messages. The first message of a device is sent one interval after the
// device is first seen connected, so restarts do not cause message bursts.
func StartGroupScheduledMessages(ctx context.Context, manager *DeviceManager, interval time.Duration) {
	if manager == nil {
		logrus.Warn("[GROUP_SCHEDULE] device manager is nil; scheduler not started")
		return
	}
	if interval <= 0 {
		interval = 6 * time.Hour
	}

	scheduler := &groupMessageScheduler{
		manager:  manager,
		interval: interval,
		nextAt:   make(map[string]time.Time),
		round:    make(map[string]int),
		running:  make(map[string]bool),
	}
	go scheduler.run(ctx)
}

func (s *groupMessageScheduler) run(ctx context.Context) {
	ticker := time.NewTicker(groupScheduleCheckInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			s.tick(ctx)
		case <-ctx.Done():
			return
		}
	}
}

// tick starts a broadcast for every connected device whose turn has come.
func (s *groupMessageScheduler) tick(ctx context.Context) {
	now := time.Now()
	for _, instance := range s.manager.ListDevices() {
		if instance == nil {
			continue
		}
		client := instance.GetClient()
		if client == nil || !client.IsConnected() || !client.IsLoggedIn() {
			continue
		}
		id := instance.ID()

		s.mu.Lock()
		due, known := s.nextAt[id]
		if !known {
			s.nextAt[id] = now.Add(s.interval)
			s.mu.Unlock()
			continue
		}
		if now.Before(due) || s.running[id] {
			s.mu.Unlock()
			continue
		}
		s.running[id] = true
		s.nextAt[id] = now.Add(s.interval)
		round := s.round[id]
		s.round[id] = round + 1
		s.mu.Unlock()

		go s.broadcast(ctx, instance, client, round)
	}
}

// broadcast sends the message for this round to every eligible group, pausing
// between groups to stay well below WhatsApp's anti-spam thresholds.
func (s *groupMessageScheduler) broadcast(ctx context.Context, instance *DeviceInstance, client *whatsmeow.Client, round int) {
	id := instance.ID()
	defer func() {
		if r := recover(); r != nil {
			logrus.Errorf("[GROUP_SCHEDULE] recovered from panic for device %s: %v", id, r)
		}
		s.mu.Lock()
		s.running[id] = false
		s.mu.Unlock()
	}()

	ctx = ContextWithDevice(ctx, instance)

	groups, err := client.GetJoinedGroups(ctx)
	if err != nil {
		logrus.Warnf("[GROUP_SCHEDULE] failed to list groups for device %s: %v", id, err)
		return
	}

	templates := loadScheduledMessageTemplates()
	if len(templates) == 0 {
		return
	}
	template := templates[round%len(templates)]
	repo := instance.GetChatStorage()

	gap := config.GroupScheduledMessagesGap
	if gap < 0 {
		gap = 0
	}

	sent := 0
	for _, group := range groups {
		if group == nil || !jidAllowed(config.GroupScheduledMessagesGroups, group.JID) {
			continue
		}
		if ctx.Err() != nil || !client.IsConnected() {
			return
		}

		groupName := strings.TrimSpace(group.GroupName.Name)
		if groupName == "" {
			groupName = "this group"
		}

		text := renderScheduledMessage(template, groupName)
		if err := sendBotText(ctx, client, repo, group.JID, text, nil); err != nil {
			logrus.Warnf("[GROUP_SCHEDULE] failed to send to %s: %v", group.JID, err)
		} else {
			sent++
		}

		select {
		case <-time.After(gap):
		case <-ctx.Done():
			return
		}
	}
	logrus.Infof("[GROUP_SCHEDULE] device %s: sent message %d of %d to %d group(s)", id, round%len(templates)+1, len(templates), sent)
}

// renderScheduledMessage fills the {bot} and {group} placeholders.
func renderScheduledMessage(template, groupName string) string {
	return strings.NewReplacer(
		"{bot}", botDisplayName(),
		"{group}", groupName,
	).Replace(template)
}

// loadScheduledMessageTemplates reads the message file on every round, so edits
// apply without a restart, and falls back to the built-in messages.
func loadScheduledMessageTemplates() []string {
	if path := strings.TrimSpace(config.GroupScheduledMessagesFile); path != "" {
		data, err := os.ReadFile(path)
		switch {
		case err == nil:
			if blocks := parseMessageBlocks(string(data)); len(blocks) > 0 {
				return blocks
			}
		case !os.IsNotExist(err):
			logrus.Warnf("[GROUP_SCHEDULE] could not read %s, using built-in messages: %v", path, err)
		}
	}
	return defaultScheduledMessages
}

// parseMessageBlocks splits a message file into messages separated by a line
// that contains only "---". Blank blocks are dropped.
func parseMessageBlocks(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")

	var blocks []string
	var current []string
	flush := func() {
		if text := strings.TrimSpace(strings.Join(current, "\n")); text != "" {
			blocks = append(blocks, text)
		}
		current = nil
	}

	for _, line := range strings.Split(raw, "\n") {
		if strings.TrimSpace(line) == "---" {
			flush()
			continue
		}
		current = append(current, line)
	}
	flush()
	return blocks
}
