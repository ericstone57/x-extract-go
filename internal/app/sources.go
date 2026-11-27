package app

import (
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/source"
	"github.com/yourusername/x-extract-go/internal/source/gallery"
	"github.com/yourusername/x-extract-go/internal/source/telegram"
	"github.com/yourusername/x-extract-go/internal/source/threads"
	"github.com/yourusername/x-extract-go/internal/source/x"
	"github.com/yourusername/x-extract-go/pkg/logger"
)

// TelegramStore is the persistence the Telegram source uses for channel
// names and cached captions.
type TelegramStore interface {
	domain.TelegramChannelRepository
	domain.TelegramMessageCacheRepository
}

// NewSources registers every platform. A link goes to the first source
// that matches it, so the gallery-dl catch-all stays last. To add a
// platform, write a source.Source and add it here.
func NewSources(config *domain.Config, store TelegramStore, events *logger.MultiLogger) *source.Registry {
	cookies := config.Download.CookiesDir()
	all := gallery.New(&config.GalleryDL, cookies)
	return source.NewRegistry(
		x.New(&config.Twitter, all), // photo-only posts fall back to gallery-dl
		telegram.New(&config.Telegram, config.Download.IncomingDir(), events, store, store),
		gallery.ForSites(domain.PlatformInstagram, &config.GalleryDL, cookies, "instagram.com"),
		threads.New(cookies),
		all,
	)
}
