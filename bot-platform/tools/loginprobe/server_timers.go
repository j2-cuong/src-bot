package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"kiemthe/bot-platform/bot-runtime/gamestate"
)

// [FIX_SERVER_TIMER_CHECK 2026-09-06] Vì sao có file này: lịch trong DB nói bot
// phải về báo danh Tống Kim lúc 10:50 và đánh 55 phút, nhưng GIỜ THẬT là do
// server quyết định — tasklist.ini của Gamecenter (mốc gọi ScheduleSongJin,
// PKStart của Bạch Hổ Đường) và define.lua của trận (TIMER_SIGNUP 10 phút,
// TIMER_GAME 45 phút). Ai sửa mấy khóa đó là lịch của bot lệch với server: bot
// về báo danh khi cổng chưa mở, hoặc còn đang đánh thì bị đá ra — nhìn từ ngoài
// chỉ thấy "bot chạy sai quy trình" mà không ai biết vì sao.
//
// Ở đây đối chiếu lúc khởi động và NÓI THẲNG cái nào lệch. Không chặn khởi động:
// server là của người vận hành, họ có quyền đổi; việc của bot là báo cho biết,
// và AutoStart có nút khôi phục các khóa đó về đúng lịch.

// serverTimerFinding là một điểm lệch giữa script server và lịch trong DB.
type serverTimerFinding struct {
	Item     string // khóa/mốc đang nói tới
	Expected string
	Actual   string
	File     string
}

// tongKimSignupMinutes/tongKimBattleMinutes là giá trị chuẩn của bản server này
// (đúng cái build-loginprobe.bat vẫn kiểm tra): báo danh 10 phút, đánh 45 phút.
const (
	tongKimSignupMinutes = 10
	tongKimBattleMinutes = 45
)

var (
	timerSignupPattern = regexp.MustCompile(`Battle\.TIMER_SIGNUP\s*=\s*Env\.GAME_FPS\s*\*\s*60\s*\*\s*(\d+)`)
	timerGamePattern   = regexp.MustCompile(`Battle\.TIMER_GAME\s*=\s*Env\.GAME_FPS\s*\*\s*60\s*\*\s*(\d+)`)
)

// verifyServerActivityTimers đối chiếu giờ hoạt động trong DB với script server.
// Chỉ đọc, không sửa gì.
func verifyServerActivityTimers(store *gamestate.Store) {
	if store == nil {
		return
	}
	iniPath, err := resolveGameStateIniPath()
	if err != nil {
		return
	}
	serverRoot := filepath.Dir(filepath.Dir(iniPath)) // <server>/Gameserver/GS1servercfg.ini
	definePath := filepath.Join(serverRoot, "Gameserver", "script", "mission", "battle", "define.lua")
	taskPath := filepath.Join(serverRoot, "Gamecenter", "setting", "scheduletask", "tasklist.ini")

	findings := make([]serverTimerFinding, 0, 4)

	signup, battle, defineErr := readBattleTimers(definePath)
	switch {
	case defineErr != nil:
		fmt.Fprintf(os.Stderr, "SERVER_TIMER_CHECK_SKIP file=%q error=%q\n", definePath, clean(defineErr))
	default:
		if signup != tongKimSignupMinutes {
			findings = append(findings, serverTimerFinding{
				Item: "Battle.TIMER_SIGNUP", Expected: fmt.Sprintf("%d phút", tongKimSignupMinutes),
				Actual: fmt.Sprintf("%d phút", signup), File: definePath})
		}
		if battle != tongKimBattleMinutes {
			findings = append(findings, serverTimerFinding{
				Item: "Battle.TIMER_GAME", Expected: fmt.Sprintf("%d phút", tongKimBattleMinutes),
				Actual: fmt.Sprintf("%d phút", battle), File: definePath})
		}
	}

	tasks, taskErr := readScheduleTaskTimes(taskPath)
	if taskErr != nil {
		fmt.Fprintf(os.Stderr, "SERVER_TIMER_CHECK_SKIP file=%q error=%q\n", taskPath, clean(taskErr))
	}

	// Giờ trong DB phải có mặt trong danh sách mốc server gọi hàm tương ứng.
	// ScheduleSongJin = mở trận Tống Kim; PKStart = mở Bạch Hổ Đường.
	activityToScriptFun := map[string]string{
		"TONG_KIM": "ScheduleSongJin",
		"BHD":      "PKStart",
	}
	for _, row := range store.ActivityRules() {
		if !row.Enabled {
			continue
		}
		scriptFun, tracked := activityToScriptFun[row.Activity]
		if !tracked || taskErr != nil {
			continue
		}
		wanted := strings.ReplaceAll(strings.TrimSpace(row.StartTime), ":", "")
		if len(wanted) != 4 {
			continue
		}
		if !containsTaskTime(tasks[scriptFun], wanted) {
			findings = append(findings, serverTimerFinding{
				Item:     fmt.Sprintf("%s/%s (%s)", row.Activity, row.OccurrenceID, scriptFun),
				Expected: "có mốc " + wanted,
				Actual:   "tasklist chỉ có " + strings.Join(tasks[scriptFun], ", "),
				File:     taskPath,
			})
		}
		// Thời lượng Tống Kim phải khớp báo danh + đánh của define.lua, nếu
		// không thì bot rời trận sớm (hoặc nán lại sau khi server đã đóng).
		if row.Activity == "TONG_KIM" && defineErr == nil && row.DurationMinutes != signup+battle {
			findings = append(findings, serverTimerFinding{
				Item:     fmt.Sprintf("TONG_KIM/%s thời lượng", row.OccurrenceID),
				Expected: fmt.Sprintf("%d phút (lịch trong DB)", row.DurationMinutes),
				Actual:   fmt.Sprintf("%d phút (TIMER_SIGNUP %d + TIMER_GAME %d)", signup+battle, signup, battle),
				File:     definePath,
			})
		}
	}

	if len(findings) == 0 {
		fmt.Printf("SERVER_TIMER_OK signup=%dm battle=%dm source=%q\n", signup, battle, taskPath)
		return
	}
	fmt.Fprintf(os.Stderr, "SERVER_TIMER_MISMATCH count=%d hint=%q\n", len(findings),
		"SERVER ĐÃ BỊ CHỈNH SỬA so với lịch trong DB — bot sẽ chạy KHÔNG đúng quy trình. "+
			"Mở AutoStart > LỊCH HOẠT ĐỘNG > KHÔI PHỤC SCRIPT SERVER để đưa các khóa này về đúng lịch.")
	for _, finding := range findings {
		fmt.Fprintf(os.Stderr, "SERVER_TIMER_MISMATCH_ITEM item=%q expected=%q actual=%q file=%q\n",
			finding.Item, finding.Expected, finding.Actual, finding.File)
	}
}

// readBattleTimers đọc TIMER_SIGNUP/TIMER_GAME (đơn vị phút) từ define.lua.
func readBattleTimers(path string) (int, int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, err
	}
	text := string(data)
	signupMatch := timerSignupPattern.FindStringSubmatch(text)
	gameMatch := timerGamePattern.FindStringSubmatch(text)
	if signupMatch == nil || gameMatch == nil {
		return 0, 0, fmt.Errorf("không tìm thấy Battle.TIMER_SIGNUP/TIMER_GAME")
	}
	signup, err := strconv.Atoi(signupMatch[1])
	if err != nil {
		return 0, 0, err
	}
	battle, err := strconv.Atoi(gameMatch[1])
	if err != nil {
		return 0, 0, err
	}
	return signup, battle, nil
}

// readScheduleTaskTimes gom các mốc TaskTime_xx theo ScriptFun của tasklist.ini
// (một ScriptFun có thể xuất hiện ở nhiều block Task_xx).
func readScheduleTaskTimes(path string) (map[string][]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	result := make(map[string][]string)
	scriptFun := ""
	pending := make([]string, 0, 8)
	flush := func() {
		if scriptFun != "" && len(pending) > 0 {
			result[scriptFun] = append(result[scriptFun], pending...)
		}
		pending = pending[:0]
	}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			flush()
			scriptFun = ""
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		switch {
		case strings.EqualFold(key, "ScriptFun"):
			scriptFun = value
		case strings.HasPrefix(strings.ToLower(key), "tasktime_"):
			pending = append(pending, normalizeTaskTime(value))
		}
	}
	flush()
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	for key := range result {
		sort.Strings(result[key])
	}
	return result, nil
}

// normalizeTaskTime đưa "830" về "0830" để so khớp với "HH:MM" của lịch.
func normalizeTaskTime(value string) string {
	digits := strings.TrimSpace(value)
	for len(digits) < 4 {
		digits = "0" + digits
	}
	return digits
}

func containsTaskTime(times []string, wanted string) bool {
	for _, item := range times {
		if item == wanted {
			return true
		}
	}
	return false
}
