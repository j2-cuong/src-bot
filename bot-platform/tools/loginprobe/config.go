package main

import (
	"errors"
	"fmt"
	"math"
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
	base, err := credentialStateBasePath()
	if err != nil {
		return "", err
	}
	return base + runtimeShardStateSuffix(), nil
}

func credentialStateBasePath() (string, error) {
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
	return filepath.Join(filepath.Dir(executable), "loginprobe.queue-state.bin"+runtimeShardStateSuffix()), nil
}

func desiredActiveStatePath() (string, error) {
	base, err := desiredActiveStateBasePath()
	if err != nil {
		return "", err
	}
	return base + runtimeShardStateSuffix(), nil
}

func desiredActiveStateBasePath() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(executable), "loginprobe.desired-active.bin"), nil
}

func runtimeShardStateSuffix() string {
	if runtimeShardConfig.Count <= 1 {
		return ""
	}
	return fmt.Sprintf(".shard-%02d-of-%02d", runtimeShardConfig.Index, runtimeShardConfig.Count)
}

func resolveLuaCommandDirectory() (string, error) {
	if configured := strings.TrimSpace(os.Getenv("BOT_GAMESERVER_DIR")); configured != "" {
		absolute, err := filepath.Abs(configured)
		if err != nil {
			return "", fmt.Errorf("resolve BOT_GAMESERVER_DIR: %w", err)
		}
		return resolveLuaCommandDirectoryFromCandidates([]string{absolute})
	}
	return resolveLuaCommandDirectoryFromCandidates(gameServerDirectories())
}

func resolveLuaCommandDirectoryFromCandidates(candidates []string) (string, error) {
	checked := make([]string, 0, len(candidates))
	for _, gameServerDirectory := range candidates {
		checked = append(checked, gameServerDirectory)
		if !isOperationalGameServerDirectory(gameServerDirectory) {
			continue
		}
		queueDirectory := filepath.Join(gameServerDirectory, "bot-control")
		if err := os.MkdirAll(queueDirectory, 0o700); err != nil {
			return "", err
		}
		return queueDirectory, nil
	}
	return "", fmt.Errorf("operational Gameserver directory not found (checked %s)", strings.Join(checked, ", "))
}

// A deploy package can contain a partial Gameserver tree beside loginprobe.exe.
// Only a directory with both runtime settings and the first GS executable is
// allowed to receive live Lua commands.
func isOperationalGameServerDirectory(directory string) bool {
	info, err := os.Stat(directory)
	if err != nil || !info.IsDir() {
		return false
	}
	settingInfo, err := os.Stat(filepath.Join(directory, "setting"))
	if err != nil || !settingInfo.IsDir() {
		return false
	}
	serverInfo, err := os.Stat(filepath.Join(directory, "GS1.exe"))
	return err == nil && !serverInfo.IsDir()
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
	appendCandidate := func(candidate string) {
		candidate = filepath.Clean(candidate)
		key := strings.ToLower(candidate)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		result = append(result, candidate)
	}
	if configured := strings.TrimSpace(os.Getenv("BOT_GAMESERVER_DIR")); configured != "" {
		if absolute, err := filepath.Abs(configured); err == nil {
			appendCandidate(absolute)
		}
	}
	for _, start := range starts {
		current, err := filepath.Abs(start)
		if err != nil {
			continue
		}
		for depth := 0; depth < 8; depth++ {
			appendCandidate(filepath.Join(current, "server", "Gameserver"))
			appendCandidate(filepath.Join(current, "Sever", "Gameserver"))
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

func configuredFloat(name string, defaultValue, minimum, maximum float64) (float64, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return defaultValue, nil
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed < minimum || parsed > maximum {
		return 0, fmt.Errorf("%s must be between %g and %g", name, minimum, maximum)
	}
	return parsed, nil
}
