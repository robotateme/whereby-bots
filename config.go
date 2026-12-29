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

type Config struct {
	Bot struct {
		Nickname      string
		Room          string
		Count         int
		Duration      time.Duration
		JoinTimeout   time.Duration `yaml:"join_timeout"`
		JoinInterval  time.Duration `yaml:"join_interval"`
		KnockInterval time.Duration `yaml:"knock_interval"`
		RejoinOnKick  bool          `yaml:"rejoin_on_kick"`
	}
	Browser struct{ Headless bool }
	Media   struct{ File string }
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
	if config.Media.File != "" && !filepath.IsAbs(config.Media.File) {
		config.Media.File = filepath.Join(filepath.Dir(path), config.Media.File)
	}
	return config, nil
}

type session struct {
	nickname string
	address  string
}

func (c Config) sessions() ([]session, error) {
	bot := c.Bot
	if bot.Count <= 0 || bot.KnockInterval <= 0 {
		return nil, errors.New("check count and knock_interval")
	}
	if bot.JoinInterval < 0 {
		return nil, errors.New("join_interval must be zero or positive")
	}
	if !roomAddress.MatchString(bot.Room) {
		return nil, errors.New("expected https://whereby.com/room")
	}
	if strings.TrimSpace(bot.Nickname) == "" || strings.ContainsAny(bot.Nickname, "\r\n\x00") || bot.Duration <= 0 || bot.JoinTimeout <= 0 {
		return nil, errors.New("check nickname, duration and join_timeout")
	}

	var sessions []session
	for i := range bot.Count {
		nickname := bot.Nickname
		if i > 0 {
			nickname = fmt.Sprintf("%s %d", bot.Nickname, i+1)
		}
		query := url.Values{"displayName": {nickname}}.Encode()
		sessions = append(sessions, session{nickname: nickname, address: bot.Room + "?" + query})
	}
	return sessions, nil
}
