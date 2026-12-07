package telegram

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/source"
)

var tdlUsernamePattern = regexp.MustCompile(`\s+(\S+)\s+(-|\d+:.*)$`)

// FetchChannelList executes `tdl chat ls` and parses channel ID and name mappings.
func (d *Source) FetchChannelList(ctx context.Context) (map[string]*domain.TelegramChannel, error) {
	args := append(d.tdlBaseArgs(), "chat", "ls")

	cmdCtx, cancel := context.WithTimeout(ctx, telegramChannelListTimeout)
	defer cancel()

	output, err := source.RunCommand(cmdCtx, d.toolsDir(), d.config.TDLBinary, args...)
	if err != nil {
		if cmdCtx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("tdl chat ls timed out after %s", telegramChannelListTimeout)
		}
		return nil, fmt.Errorf("failed to execute tdl chat ls: %w — %s", err, strings.TrimSpace(string(output)))
	}

	return parseTDLChatList(string(output))
}

// parseTDLChatList parses the output of `tdl chat ls`.
func parseTDLChatList(output string) (map[string]*domain.TelegramChannel, error) {
	channels := make(map[string]*domain.TelegramChannel)

	scanner := bufio.NewScanner(strings.NewReader(output))
	lineNum := 0

	for scanner.Scan() {
		line := scanner.Text()
		lineNum++

		// Skip header and empty lines
		if lineNum == 1 || strings.TrimSpace(line) == "" {
			continue
		}

		if channel := parseTDLChatLine(line); channel != nil {
			channels[channel.ChannelID] = channel
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("error scanning tdl output: %w", err)
	}

	return channels, nil
}

// parseTDLChatLine parses one row of `tdl chat ls` ("ID Type VisibleName Username Topics").
func parseTDLChatLine(line string) *domain.TelegramChannel {
	fields := strings.Fields(line)
	if len(fields) < 3 {
		return nil
	}

	channelID := fields[0]
	if _, err := strconv.ParseInt(channelID, 10, 64); err != nil {
		return nil
	}

	channelType := fields[1]
	if channelType != "channel" && channelType != "group" && channelType != "private" {
		return nil
	}

	remaining := strings.Join(fields[2:], " ")
	visibleName := ""
	username := "-"

	if match := tdlUsernamePattern.FindStringSubmatch(remaining); match != nil {
		username = match[1]
		if idx := strings.LastIndex(remaining, match[0]); idx > 0 {
			visibleName = strings.TrimSpace(remaining[:idx])
		}
	} else {
		visibleName = fields[2]
	}

	visibleName = strings.TrimSpace(strings.TrimSuffix(visibleName, "..."))
	if visibleName == "" || visibleName == "-" {
		return nil
	}

	return &domain.TelegramChannel{
		ChannelID:   channelID,
		ChannelName: visibleName,
		ChannelType: channelType,
		Username:    username,
	}
}

// UpdateChannelListIfNeeded checks if the channel list needs updating and refreshes it.
func (d *Source) UpdateChannelListIfNeeded(ctx context.Context) error {
	if d.channelRepo == nil {
		return nil
	}

	shouldUpdate, err := d.channelRepo.ShouldUpdateChannelList(domain.ChannelUpdateMaxAge)
	if err != nil {
		if d.eventLogger != nil {
			d.eventLogger.LogAppError("failed to check if channel list needs updating", slog.Any("error", err))
		}
		return nil // Don't block downloads on this error
	}

	if !shouldUpdate {
		return nil
	}

	if d.eventLogger != nil {
		d.eventLogger.LogQueueEvent("telegram_channel_update_start",
			slog.String("reason", "channel list needs updating"))
	}

	channels, err := d.FetchChannelList(ctx)
	if err != nil {
		if d.eventLogger != nil {
			d.eventLogger.LogAppError("failed to fetch channel list", slog.Any("error", err))
		}
		return nil
	}

	if err := d.channelRepo.UpdateChannelList(channels); err != nil {
		if d.eventLogger != nil {
			d.eventLogger.LogAppError("failed to update channel list in database", slog.Any("error", err))
		}
		return nil
	}

	if d.eventLogger != nil {
		d.eventLogger.LogQueueEvent("telegram_channel_update_complete",
			slog.Int("channels_count", len(channels)))
	}

	return nil
}

// GetChannelName retrieves the channel name for channelID, falling back to channelID.
func (d *Source) GetChannelName(channelID string) string {
	if d.channelRepo == nil {
		return channelID
	}

	name, err := d.channelRepo.GetChannelName(channelID)
	if err != nil {
		if d.eventLogger != nil {
			d.eventLogger.LogAppError("failed to get channel name",
				slog.Any("error", err), slog.String("channel_id", channelID))
		}
		return channelID
	}

	if name == "" {
		return channelID
	}

	return name
}
