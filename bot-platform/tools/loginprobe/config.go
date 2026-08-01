package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"kiemthe/bot-platform/bot-runtime/registration"
)

func registrationConfigFromEnvironment() (registration.Config, error) {
	port, err := configuredInt("BOT_DB_PORT", 3306, 1, 65535)
	if err != nil {
		return registration.Config{}, err
	}
	config := registration.Config{
		Host:     strings.TrimSpace(os.Getenv("BOT_DB_HOST")),
		Port:     uint16(port),
		User:     strings.TrimSpace(os.Getenv("BOT_DB_USER")),
		Password: os.Getenv("BOT_DB_PASSWORD"),
		Database: strings.TrimSpace(os.Getenv("BOT_DB_NAME")),
	}
	if config.User == "" {
		return registration.Config{}, errors.New("BOT_DB_USER is required")
	}
	if config.Database == "" {
		return registration.Config{}, errors.New("BOT_DB_NAME is required")
	}
	return config, nil
}

func credentialStatePath() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(executable), "loginprobe.credentials"), nil
}

func queueCheckpointPath() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(executable), "loginprobe.queue-state.bin"), nil
}

func resolveLuaCommandDirectory() (string, error) {
	candidates := gameServerDirectories()
	checked := make([]string, 0, len(candidates))
	for _, gameServerDirectory := range candidates {
		checked = append(checked, gameServerDirectory)
		if info, err := os.Stat(gameServerDirectory); err == nil && info.IsDir() {
			queueDirectory := filepath.Join(gameServerDirectory, "bot-control")
			if err := os.MkdirAll(queueDirectory, 0o700); err != nil {
				return "", err
			}
			return queueDirectory, nil
		}
	}
	return "", fmt.Errorf("Gameserver bot-control directory not found (checked %s)", strings.Join(checked, ", "))
}

func gameServerDirectories() []string {
	starts := make([]string, 0, 2)
	if executable, err := os.Executable(); err == nil {
		starts = append(starts, filepath.Dir(executable))
	}
	if cwd, err := os.Getwd(); err == nil {
		starts = append(starts, cwd)
	}

	result := make([]string, 0, 12)
	seen := make(map[string]struct{})
	for _, start := range starts {
		current, err := filepath.Abs(start)
		if err != nil {
			continue
		}
		for depth := 0; depth < 8; depth++ {
			candidate := filepath.Clean(filepath.Join(current, "Sever", "Gameserver"))
			key := strings.ToLower(candidate)
			if _, exists := seen[key]; !exists {
				seen[key] = struct{}{}
				result = append(result, candidate)
			}
			parent := filepath.Dir(current)
			if parent == current {
				break
			}
			current = parent
		}
	}
	return result
}

func configuredBool(name string, defaultValue bool) (bool, error) {
	value := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	if value == "" {
		return defaultValue, nil
	}
	switch value {
	case "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("%s must be true or false", name)
	}
}

func configuredInt(name string, defaultValue, minimum, maximum int) (int, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return defaultValue, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < minimum || parsed > maximum {
		return 0, fmt.Errorf("%s must be between %d and %d", name, minimum, maximum)
	}
	return parsed, nil
}
