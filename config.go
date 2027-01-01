package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var roomAddress = regexp.MustCompile(`^https://whereby\.com/[A-Za-z0-9_-]+/?$`)

type runProfile string

const (
	profileStandard runProfile = "standard"
	profileLight    runProfile = "light"

	maxStandardBots  = 16
	maxLightBots     = 50
	maxBotDuration   = 24 * time.Hour
	maxJoinTimeout   = 24 * time.Hour
	maxJoinInterval  = 10 * time.Minute
	maxKnockInterval = 5 * time.Minute
)

type BotSettings struct {
	Nickname      string
	Room          string
	Duration      time.Duration
	JoinTimeout   time.Duration `yaml:"join_timeout"`
	KnockInterval time.Duration `yaml:"knock_interval"`
	RejoinOnKick  bool          `yaml:"rejoin_on_kick"`
}

type Config struct {
	Profile runProfile
	Bot     struct {
		BotSettings  `yaml:",inline"`
		Count        int
		JoinInterval time.Duration `yaml:"join_interval"`
		WaitForRoom  bool          `yaml:"wait_for_room"`
	}
	Browser struct {
		Headless bool
		LowData  bool `yaml:"low_data"`
	}
	Media        mediaConfig
	Log          struct{ File string }
	BotOverrides map[int]botOverride `yaml:"bot_overrides"`
	configDir    string
}

type botOverride struct {
	Nickname      *string
	Room          *string
	Duration      *time.Duration
	JoinTimeout   *time.Duration `yaml:"join_timeout"`
	KnockInterval *time.Duration `yaml:"knock_interval"`
	RejoinOnKick  *bool          `yaml:"rejoin_on_kick"`
	Browser       struct {
		Headless *bool
		LowData  *bool `yaml:"low_data"`
	}
	Media mediaOverride
}

type mediaConfig struct {
	File      string
	Video     string
	Audio     string
	TestNoise bool `yaml:"test_noise"`
}

type mediaOverride struct {
	File  *string
	Video *string
	Audio *string
}

func (media mediaConfig) input() (mediaInput, error) {
	if media.File != "" {
		if media.Video != "" || media.Audio != "" {
			return mediaInput{}, errors.New("media.file cannot be combined with media.video or media.audio")
		}
		return mediaInput{video: media.File, audio: media.File}, nil
	}
	if (media.Video == "") != (media.Audio == "") {
		return mediaInput{}, errors.New("separate media requires both media.video and media.audio")
	}
	return mediaInput{video: media.Video, audio: media.Audio}, nil
}

func (c Config) sessionMedia(defaults mediaInput, override mediaOverride) (mediaInput, error) {
	if override.File != nil {
		defaults = mediaInput{}
	}
	return mediaConfig{
		File:  c.localPath(valueOr(override.File, "")),
		Video: c.localPath(valueOr(override.Video, defaults.video)),
		Audio: c.localPath(valueOr(override.Audio, defaults.audio)),
	}.input()
}

func loadConfig(path string) (Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	defer file.Close()

	var config Config
	config.Bot.Count = 1
	config.Bot.KnockInterval = 3 * time.Second
	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)
	if err := decoder.Decode(&config); err != nil {
		return Config{}, fmt.Errorf("decode config %q: %w", path, err)
	}
	config.configDir, err = filepath.Abs(filepath.Dir(path))
	if err != nil {
		return Config{}, err
	}
	config.Media.File = config.localPath(config.Media.File)
	config.Media.Video = config.localPath(config.Media.Video)
	config.Media.Audio = config.localPath(config.Media.Audio)
	config.Log.File = config.localPath(config.Log.File)
	return config, nil
}

func (c Config) localPath(path string) string {
	if path == "" {
		return ""
	}
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(c.configDir, path)
}

type session struct {
	BotSettings
	address  string
	headless bool
	lowData  bool
	media    mediaInput
}

func valueOr[T any](override *T, fallback T) T {
	if override != nil {
		return *override
	}
	return fallback
}

func (c Config) sessions() ([]session, error) {
	switch c.Profile {
	case "", profileStandard, profileLight:
	default:
		return nil, fmt.Errorf("unknown profile %q: expected standard or light", c.Profile)
	}
	bot := c.Bot
	if bot.Count <= 0 {
		return nil, errors.New("count must be positive")
	}
	maxBots := maxStandardBots
	if c.Profile == profileLight {
		maxBots = maxLightBots
	}
	if bot.Count > maxBots {
		return nil, fmt.Errorf("count %d exceeds the %s profile limit of %d bots", bot.Count, profileName(c.Profile), maxBots)
	}
	if bot.JoinInterval < 0 {
		return nil, errors.New("join_interval must be zero or positive")
	}
	if bot.JoinInterval > maxJoinInterval {
		return nil, fmt.Errorf("join_interval exceeds %s", maxJoinInterval)
	}
	for index := range c.BotOverrides {
		if index < 1 || index > bot.Count {
			return nil, fmt.Errorf("bot_overrides: bot %d is outside 1..%d", index, bot.Count)
		}
	}
	defaultMedia, err := c.Media.input()
	if err != nil {
		return nil, err
	}
	if c.Media.TestNoise && defaultMedia != (mediaInput{}) {
		return nil, errors.New("media.test_noise can only be enabled when no media source is configured")
	}

	var sessions []session
	for i := range bot.Count {
		index := i + 1
		override := c.BotOverrides[index]
		settings := BotSettings{
			Nickname:      valueOr(override.Nickname, bot.Nickname),
			Room:          valueOr(override.Room, bot.Room),
			Duration:      valueOr(override.Duration, bot.Duration),
			JoinTimeout:   valueOr(override.JoinTimeout, bot.JoinTimeout),
			KnockInterval: valueOr(override.KnockInterval, bot.KnockInterval),
			RejoinOnKick:  valueOr(override.RejoinOnKick, bot.RejoinOnKick),
		}
		if !roomAddress.MatchString(settings.Room) {
			return nil, fmt.Errorf("bot %d: expected https://whereby.com/room", index)
		}
		if strings.TrimSpace(settings.Nickname) == "" || strings.ContainsAny(settings.Nickname, "\r\n\x00") ||
			settings.Duration <= 0 || settings.JoinTimeout <= 0 || settings.KnockInterval <= 0 {
			return nil, fmt.Errorf("bot %d: nickname, duration, join_timeout and knock_interval must be set to valid positive values", index)
		}
		if settings.Duration > maxBotDuration {
			return nil, fmt.Errorf("bot %d: duration exceeds %s", index, maxBotDuration)
		}
		if settings.JoinTimeout > maxJoinTimeout {
			return nil, fmt.Errorf("bot %d: join_timeout exceeds %s", index, maxJoinTimeout)
		}
		if settings.KnockInterval > maxKnockInterval {
			return nil, fmt.Errorf("bot %d: knock_interval exceeds %s", index, maxKnockInterval)
		}
		if index > 1 && override.Nickname == nil {
			settings.Nickname = fmt.Sprintf("%s %d", settings.Nickname, index)
		}
		media, err := c.sessionMedia(defaultMedia, override.Media)
		if err != nil {
			return nil, fmt.Errorf("bot %d: %w", index, err)
		}
		query := url.Values{"displayName": {settings.Nickname}}.Encode()
		sessions = append(sessions, session{
			BotSettings: settings,
			address:     settings.Room + "?" + query,
			headless:    valueOr(override.Browser.Headless, c.Browser.Headless),
			lowData:     valueOr(override.Browser.LowData, c.Browser.LowData),
			media:       media,
		})
	}
	return sessions, nil
}

func profileName(profile runProfile) string {
	if profile == "" {
		return string(profileStandard)
	}
	return string(profile)
}
