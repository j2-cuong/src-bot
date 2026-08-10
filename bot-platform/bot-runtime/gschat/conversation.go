package gschat

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Intent is deliberately small and immutable. Every bot shares the same
// classifier and response corpus; per-peer state only retains the last intent
// and a short topic.
type Intent string

const (
	IntentGreeting        Intent = "greeting"
	IntentIdentity        Intent = "identity"
	IntentLocation        Intent = "location"
	IntentActivity        Intent = "activity"
	IntentLevel           Intent = "level"
	IntentFaction         Intent = "faction"
	IntentTeam            Intent = "team"
	IntentHelp            Intent = "help"
	IntentPK              Intent = "pk"
	IntentTrade           Intent = "trade"
	IntentGameKnowledge   Intent = "game_knowledge"
	IntentThanks          Intent = "thanks"
	IntentApology         Intent = "apology"
	IntentCompliment      Intent = "compliment"
	IntentGoodbye         Intent = "goodbye"
	IntentLaughter        Intent = "laughter"
	IntentInsult          Intent = "insult"
	IntentUnknownQuestion Intent = "unknown_question"
	IntentStatement       Intent = "statement"
)

type Analysis struct {
	Intent     Intent
	Topic      string
	Question   bool
	Confidence uint8
	Toxic      bool
}

type Persona uint8

const (
	PersonaCalm Persona = iota
	PersonaWitty
	PersonaBlunt
	PersonaCompetitive
	PersonaFriendly
)

func PersonaFor(role string) Persona {
	return Persona(Fingerprint(Normalize(role)) % 5)
}

func (persona Persona) String() string {
	switch persona {
	case PersonaCalm:
		return "calm"
	case PersonaWitty:
		return "witty"
	case PersonaBlunt:
		return "blunt"
	case PersonaCompetitive:
		return "competitive"
	case PersonaFriendly:
		return "friendly"
	default:
		return "unknown"
	}
}

type Snapshot struct {
	Role          string
	MapName       string
	MapID         int32
	Activity      string
	ActivityKnown bool
	Level         uint8
	LevelKnown    bool
	FactionName   string
	FactionKnown  bool
	TeamKnown     bool
	InTeam        bool
	Moving        bool
	LifeKnown     bool
	Alive         bool
	Reviving      bool
}

type ReplyInput struct {
	Text            string
	Analysis        Analysis
	PreviousIntent  Intent
	PreviousTopic   string
	Turns           uint16
	InsultCount     uint8
	DisengageInsult bool
	Channel         Channel
	Private         bool
	Persona         Persona
	Snapshot        Snapshot
	LastReplyHash   uint64
}

var (
	greetingReplies = []string{
		"Chào nhé, mình nghe đây. Có gì cứ nói.",
		"Ừ, chào bạn. Cần hỏi gì nói thẳng nhé.",
		"Hello, mình đang chạy việc nhưng vẫn đọc chat đây.",
		"Chào, có kèo hay có chuyện gì thế?",
	}
	thanksReplies = []string{
		"Không có gì nhé.",
		"Ok, giúp được là tốt rồi.",
		"Có gì đâu, chơi tiếp thôi.",
	}
	apologyReplies = []string{
		"Ừ, bỏ qua nhé. Nói chuyện tiếp bình thường thôi.",
		"Không sao, hiểu nhau là được.",
		"Ok, chuyện nhỏ thôi.",
	}
	complimentReplies = []string{
		"Cảm ơn nhé, vẫn còn phải đánh chuẩn hơn nhiều.",
		"Nghe cũng mát lòng đấy, cảm ơn nhé.",
		"Cảm ơn, có kèo thì phối hợp tiếp.",
	}
	goodbyeReplies = []string{
		"Ừ, gặp lại nhé.",
		"Ok, đi vui. Lát gặp lại.",
		"Tạm biệt, có gì nhắn sau nhé.",
	}
	laughterReplies = []string{
		"Cười gì thế :)) Có chuyện thì kể luôn.",
		"Nghe mùi có chuyện vui rồi đấy.",
		"Haha, rồi sao nữa?",
	}
	pkReplies = []string{
		"Có kèo PK thì nói rõ map và thời gian, mình mới chốt được.",
		"Muốn so damage thì vào kèo, nói rõ đang ở map nào nhé.",
		"PK được, nhưng báo đúng chỗ và mục tiêu trước đã.",
	}
	tradeReplies = []string{
		"Bạn nói rõ tên món, số lượng và giá nhé, mình mới trả lời đúng được.",
		"Giao dịch món gì? Gửi đúng tên món với giá dự kiến nhé.",
		"Có thể xem, nhưng cần tên món và giá cụ thể trước.",
	}
	insultReplies = []string{
		"Cay gì thế, nói chuyện đàng hoàng xem nào.",
		"Não để tính damage đi, đừng đem mỗi cái mồm ra PK.",
		"Muốn hơn thua thì vào kèo, chửi mãi không cộng damage đâu.",
		"Mồm mạnh thế thì tay cũng đánh cho chuẩn nhé.",
		"Bớt gắt, có chuyện thì nói thẳng. Chửi vòng quanh nghe mệt lắm.",
		"Gõ thì nhanh đấy, đánh có nhanh thế không?",
	}
	nearbyInsultReplies = []string{
		"Cay gì thế, nói chuyện đàng hoàng xem nào.",
		"Não để tính damage đi, đừng đem mỗi cái mồm ra PK.",
		"Muốn hơn thua thì vào kèo, chửi mãi không cộng damage đâu.",
		"Mồm mạnh thế thì tay cũng đánh cho chuẩn nhé.",
		"Bớt gắt, có chuyện thì nói thẳng. Chửi vòng quanh nghe mệt lắm.",
		"Gõ thì nhanh đấy, đánh có nhanh thế không?",
		"Đứng gần đây nói tiếp, đừng núp mãi sau kênh chat.",
	}
	statementReplies = []string{
		"Ừ, mình hiểu ý rồi.",
		"Ok, đoạn đó mình nắm.",
		"Mình nghe rồi, có gì cần hỏi thì nói tiếp nhé.",
	}
)

// Analyze classifies one already validated chat string. Vietnamese is folded
// to an ASCII matching form so accented and unaccented player input follow the
// same intent path.
func Analyze(text string) Analysis {
	return AnalyzeFor(text, false)
}

// AnalyzeFor only treats self-state questions as authoritative when routing
// already proved the message is private/addressed, or the text names the peer.
func AnalyzeFor(text string, assumeSelf bool) Analysis {
	return AnalyzeForRole(text, assumeSelf, "")
}

// AnalyzeForRole removes the addressed bot role from subject matching. This
// keeps "@Bot, o dau?" useful without treating "TruongTam o dau?" as a
// question about the bot merely because it arrived through private chat.
func AnalyzeForRole(text string, assumeSelf bool, addressedRole string) Analysis {
	folded := Normalize(text)
	toxic := insultIntent(text, folded)
	semanticFolded := folded
	if toxic {
		semanticFolded = stripInsultLanguage(folded)
	}
	stateSubject := removeAddressedRole(semanticFolded, Normalize(addressedRole))
	question := strings.ContainsRune(text, '?') || beginsQuestion(semanticFolded) || looksLikeStateQuestion(semanticFolded)
	trade := tradeIntent(semanticFolded)
	analysis := Analysis{Intent: IntentStatement, Topic: ShortTopic(text), Question: question}
	if toxic {
		// Never quote a raw abusive phrase back through clarification templates.
		analysis.Topic = ""
	}

	switch {
	case trade:
		analysis.Intent = IntentTrade
	case selfTrainLocationDirected(stateSubject, assumeSelf):
		analysis.Intent = IntentLocation
	case selfStateDirected(stateSubject, assumeSelf, selfStateLocation) && !locationEntityQuestion(stateSubject) &&
		containsAny(stateSubject, "o dau", "dang dau", "map nao", "cho nao", "vi tri nao"):
		analysis.Intent = IntentLocation
	case selfStateDirected(stateSubject, assumeSelf, selfStateActivity) &&
		containsAny(stateSubject, "dang lam gi", "lam gi day", "dang train", "dang farm", "dang cay",
			"dang ban khong", "dang lam nhiem vu", "dang o hoat dong", "dang choi gi"):
		analysis.Intent = IntentActivity
	case selfStateDirected(stateSubject, assumeSelf, selfStateLevel) &&
		levelStateQuestion(stateSubject):
		analysis.Intent = IntentLevel
	case selfStateDirected(stateSubject, assumeSelf, selfStateFaction) &&
		!containsAny(stateSubject, "phai nao manh", "mon phai nao", "phai manh", "phai yeu", "tot nhat") &&
		containsAny(stateSubject, "phai gi", "mon phai", "he gi", "faction"):
		analysis.Intent = IntentFaction
	case selfStateDirected(stateSubject, assumeSelf, selfStateTeam) &&
		containsAny(stateSubject, "co team", "co doi", "trong team", "doi nao", "team chua"):
		analysis.Intent = IntentTeam
	case containsAny(semanticFolded, "pk", "do sat", "thach dau", "solo", "combat", "chien", "danh nhau"):
		analysis.Intent = IntentPK
	case containsAny(semanticFolded, "lam sao", "the nao", "chi giup", "huong dan", "giup voi", "cach nao"):
		analysis.Intent = IntentHelp
	case semanticFolded == "bot" || semanticFolded == "bot?" || containsAny(semanticFolded, "may la ai", "ban la ai", "ten gi", "ten la gi", "co phai bot", "la bot", "bot a"):
		analysis.Intent = IntentIdentity
	case containsAny(semanticFolded, "cam on", "thank", "thanks", "tks", "da ta"):
		analysis.Intent = IntentThanks
	case containsAny(semanticFolded, "xin loi", "sorry", "loi cua toi", "bo qua nhe"):
		analysis.Intent = IntentApology
	case goodbyeIntent(semanticFolded):
		analysis.Intent = IntentGoodbye
	case strings.Contains(text, ":))") || strings.Contains(text, "=))") ||
		containsAny(semanticFolded, "haha", "hehe", "hihi", "kkk", "lol"):
		analysis.Intent = IntentLaughter
	case containsAny(semanticFolded,
		"ban gioi", "may gioi", "bot gioi", "gioi day", "gioi qua", "gioi ghe", "danh gioi",
		"hay day", "dinh that", "dinh qua", "xinh", "de thuong", "manh ghe", "danh hay"):
		analysis.Intent = IntentCompliment
	case containsAny(semanticFolded, "xin chao", "chao", "hello", "hi", "alo", "yo"):
		analysis.Intent = IntentGreeting
	case question:
		analysis.Intent = IntentUnknownQuestion
	}
	if toxic && analysis.Intent == IntentStatement {
		analysis.Intent = IntentInsult
	}
	analysis.Toxic = toxic
	analysis.Confidence = intentConfidence(analysis.Intent)
	return analysis
}

type selfStateKind uint8

const (
	selfStateLocation selfStateKind = iota
	selfStateActivity
	selfStateLevel
	selfStateFaction
	selfStateTeam
)

// selfStateDirected is intentionally fail-closed. Private delivery or a bot
// mention permits an omitted subject ("o dau?"), but does not make arbitrary
// names and entities refer to the bot ("TruongTam o dau?", "shop o dau?").
func selfStateDirected(folded string, assumeSelf bool, kind selfStateKind) bool {
	if folded == "" || !assumeSelf && !selfReference(folded) {
		return false
	}
	for _, token := range strings.Fields(folded) {
		if selfStateCommonToken(token) || selfStateKindToken(kind, token) {
			continue
		}
		return false
	}
	return true
}

func selfTrainLocationDirected(folded string, assumeSelf bool) bool {
	if folded == "" || !assumeSelf && !selfReference(folded) ||
		!containsAny(folded, "map nao", "o map nao", "train o dau", "farm o dau") ||
		!containsAny(folded, "train", "farm", "cay", "danh quai") {
		return false
	}
	for _, token := range strings.Fields(folded) {
		if selfStateCommonToken(token) || selfStateKindToken(selfStateLocation, token) ||
			selfStateKindToken(selfStateActivity, token) {
			continue
		}
		return false
	}
	return true
}

func selfStateCommonToken(token string) bool {
	switch token {
	case "ban", "may", "m", "bot", "ong", "ba", "oi", "a", "nhe", "nhi", "vay", "the",
		"cho", "hoi", "biet", "noi", "hien", "tai", "gio", "cua", "la", "xin", "loi",
		"cam", "on", "chao", "hello", "hi", "alo", "haha", "hehe", "hihi":
		return true
	default:
		return false
	}
}

func selfStateKindToken(kind selfStateKind, token string) bool {
	switch kind {
	case selfStateLocation:
		switch token {
		case "o", "dau", "dang", "map", "nao", "vi", "tri":
			return true
		}
	case selfStateActivity:
		switch token {
		case "dang", "lam", "gi", "day", "train", "farm", "cay", "ban", "khong", "ranh",
			"nhiem", "vu", "hoat", "dong", "choi", "quai":
			return true
		}
	case selfStateLevel:
		switch token {
		case "level", "lv", "cap", "bao", "nhieu", "may", "roi":
			return true
		}
	case selfStateFaction:
		switch token {
		case "phai", "mon", "he", "gi", "faction", "nao", "theo", "thuoc":
			return true
		}
	case selfStateTeam:
		switch token {
		case "co", "team", "doi", "trong", "nao", "chua", "roi", "khong":
			return true
		}
	}
	return false
}

func removeAddressedRole(folded, role string) string {
	if folded == "" || role == "" {
		return folded
	}
	padded := " " + folded + " "
	needle := " " + role + " "
	if !strings.Contains(padded, needle) {
		return folded
	}
	return strings.Join(strings.Fields(strings.Replace(padded, needle, " ", 1)), " ")
}

func looksLikeStateQuestion(folded string) bool {
	return levelStateQuestion(folded) || containsAny(folded,
		"o dau", "dang dau", "map nao", "cho nao", "vi tri nao",
		"dang lam gi", "lam gi day", "dang ban khong",
		"phai gi", "mon phai", "he gi", "faction",
		"co team", "co doi", "trong team", "doi nao", "team chua")
}

func levelStateQuestion(folded string) bool {
	return containsAny(folded, "level", "lv", "cap") && containsAny(folded, "bao nhieu", "may")
}

// Compose returns a reply for exactly the classified intent. Unknown questions
// get a topic-bound clarification instead of an unrelated canned answer.
func Compose(input ReplyInput) string {
	if input.DisengageInsult {
		return "Thôi, chửi đủ rồi. Khi nào nói chuyện tử tế thì nhắn tiếp."
	}
	contextTopic := input.Analysis.Topic
	if genericFollowup(input.Text) && input.PreviousTopic != "" {
		contextTopic = input.PreviousTopic
		if reply := contextualFollowup(input.PreviousIntent, contextTopic, input.Snapshot); reply != "" {
			return TruncateUTF8(reply, maxMessageBytes-1)
		}
	}

	var reply string
	switch input.Analysis.Intent {
	case IntentGreeting:
		reply = pickReply(greetingReplies, input)
	case IntentIdentity:
		role := strings.TrimSpace(input.Snapshot.Role)
		if role == "" {
			role = "mình"
		}
		reply = fmt.Sprintf("Tên mình là %s. Có gì cứ hỏi đúng việc, mình biết thì trả lời.", role)
	case IntentLocation:
		reply = locationReply(input.Snapshot)
	case IntentActivity:
		reply = activityReply(input.Snapshot)
	case IntentLevel:
		if input.Snapshot.LevelKnown {
			reply = fmt.Sprintf("Mình đang cấp %d.", input.Snapshot.Level)
		} else {
			reply = "Mình chưa nhận được dữ liệu cấp độ ổn định nên không đoán bừa."
		}
	case IntentFaction:
		if input.Snapshot.FactionKnown && input.Snapshot.FactionName != "" {
			reply = fmt.Sprintf("Mình theo %s.", input.Snapshot.FactionName)
		} else {
			reply = "Dữ liệu môn phái của mình chưa ổn định, để load xong rồi nói chuẩn nhé."
		}
	case IntentTeam:
		switch {
		case !input.Snapshot.TeamKnown:
			reply = "Mình chưa nhận xong thông tin tổ đội nên chưa dám trả lời bừa."
		case input.Snapshot.InTeam:
			reply = "Mình đang có tổ đội rồi."
		default:
			reply = "Hiện mình chưa ở trong tổ đội."
		}
	case IntentPK:
		reply = pickReply(pkReplies, input)
	case IntentTrade:
		reply = pickReply(tradeReplies, input)
	case IntentThanks:
		reply = pickReply(thanksReplies, input)
	case IntentApology:
		reply = pickReply(apologyReplies, input)
	case IntentCompliment:
		reply = pickReply(complimentReplies, input)
	case IntentGoodbye:
		reply = pickReply(goodbyeReplies, input)
	case IntentLaughter:
		reply = pickReply(laughterReplies, input)
	case IntentInsult:
		if input.Channel == ChannelNearby {
			reply = pickReply(nearbyInsultReplies, input)
		} else {
			reply = pickReply(insultReplies, input)
		}
	case IntentHelp:
		reply = clarificationReply(contextTopic, true)
	case IntentUnknownQuestion:
		reply = clarificationReply(contextTopic, false)
	default:
		reply = pickReply(statementReplies, input)
	}

	if input.Channel == ChannelWorld {
		reply = strings.TrimSpace(reply)
	}
	return TruncateUTF8(reply, maxMessageBytes-1)
}

func contextualFollowup(previous Intent, topic string, snapshot Snapshot) string {
	switch previous {
	case IntentIdentity:
		return "Ừ, cứ gọi đúng tên mình là được. Có gì hỏi cụ thể tiếp nhé."
	case IntentLocation:
		if strings.TrimSpace(snapshot.MapName) != "" {
			return fmt.Sprintf("Nếu bạn hỏi vì sao mình ở đó: hiện mình đang chạy việc tại %s, xong mới đi tiếp.", strings.TrimSpace(snapshot.MapName))
		}
		return "Mình chỉ đang báo vị trí server vừa đồng bộ; tên map chưa load đủ nên chưa nói thêm được."
	case IntentActivity:
		return "Đó là trạng thái mình đang nhận ở thời điểm này; khi đổi việc mình sẽ nói lại cho đúng."
	case IntentLevel, IntentFaction, IntentTeam:
		return "Thông tin đó lấy từ state server hiện tại, mình không đoán. Bạn muốn hỏi sâu phần nào?"
	case IntentPK:
		return "Có kèo rõ map, mục tiêu và thời gian thì mình mới chốt được, nói cụ thể nhé."
	case IntentTrade:
		return "Bạn gửi tên món, số lượng và giá cụ thể nhé; thiếu mấy phần đó mình dễ hiểu sai."
	case IntentHelp, IntentUnknownQuestion:
		return clarificationReply(topic, previous == IntentHelp)
	default:
		return ""
	}
}

func locationReply(snapshot Snapshot) string {
	switch {
	case strings.TrimSpace(snapshot.MapName) != "":
		return fmt.Sprintf("Mình đang ở %s.", strings.TrimSpace(snapshot.MapName))
	case snapshot.MapID != 0:
		return fmt.Sprintf("Mình đang ở map %d, tên map chưa load xong.", snapshot.MapID)
	default:
		return "Mình chưa nhận xong vị trí từ server nên chưa nói bừa được."
	}
}

func activityReply(snapshot Snapshot) string {
	switch {
	case snapshot.Reviving:
		return "Mình đang hồi sinh, xong mới chạy việc tiếp được."
	case snapshot.LifeKnown && !snapshot.Alive:
		return "Mình đang nằm, chờ xử lý hồi sinh đã."
	case snapshot.ActivityKnown && strings.TrimSpace(snapshot.Activity) != "" && strings.TrimSpace(snapshot.MapName) != "":
		return fmt.Sprintf("Mình đang %s ở %s.", strings.TrimSpace(snapshot.Activity), strings.TrimSpace(snapshot.MapName))
	case snapshot.ActivityKnown && strings.TrimSpace(snapshot.Activity) != "":
		return fmt.Sprintf("Mình đang %s.", strings.TrimSpace(snapshot.Activity))
	case snapshot.Moving && strings.TrimSpace(snapshot.MapName) != "":
		return fmt.Sprintf("Mình đang di chuyển ở %s.", strings.TrimSpace(snapshot.MapName))
	case snapshot.Moving:
		return "Mình đang di chuyển, chưa đứng yên."
	case strings.TrimSpace(snapshot.MapName) != "":
		return fmt.Sprintf("Mình đang chạy việc ở %s, vẫn đọc chat đây.", strings.TrimSpace(snapshot.MapName))
	default:
		return "Mình đang chờ dữ liệu game ổn định, vẫn đọc chat đây."
	}
}

func clarificationReply(topic string, help bool) string {
	topic = strings.TrimSpace(topic)
	if topic == "" {
		return "Bạn hỏi rõ hơn một chút nhé, mình chưa bắt đúng ý nên không muốn trả lời lệch."
	}
	if help {
		return fmt.Sprintf("Về “%s”: bạn nói rõ đang vướng ở bước, map hay NPC nào nhé, mình mới trả lời đúng được.", topic)
	}
	return fmt.Sprintf("Ý bạn hỏi “%s” theo hướng nào? Nói cụ thể thêm một chút để mình không trả lời lệch nhé.", topic)
}

func pickReply(options []string, input ReplyInput) string {
	if len(options) == 0 {
		return "Mình chưa biết trả lời câu này thế nào."
	}
	seed := Fingerprint(
		Normalize(input.Snapshot.Role),
		Normalize(input.Text),
		string(input.Analysis.Intent),
		strconv.Itoa(int(input.Turns)),
		strconv.Itoa(int(input.Persona)),
	)
	index := int(seed % uint64(len(options)))
	if len(options) > 1 && Fingerprint(options[index]) == input.LastReplyHash {
		index = (index + 1) % len(options)
	}
	return options[index]
}

func beginsQuestion(folded string) bool {
	return beginsAny(folded,
		"ai ", "cai gi", "gi ", "sao ", "tai sao", "vi sao", "o dau", "khi nao",
		"bao gio", "bao nhieu", "co phai", "co ", "duoc khong", "lam sao", "the nao",
		"map nao", "npc ", "boss ", "level ", "lv ", "cap ", "mon phai nao", "phai nao")
}

func selfReference(folded string) bool {
	return containsAny(folded, "ban", "may", "m", "bot", "ong", "ba")
}

func tradeIntent(folded string) bool {
	return containsAny(folded,
		"can mua", "can ban", "mua do", "mua mau", "mua thuoc", "ban do", "ban item",
		"giao dich", "trade", "mon do", "item", "gia bao nhieu", "chao gia")
}

func goodbyeIntent(folded string) bool {
	if containsAny(folded, "tam biet", "bye", "goodbye", "hen gap", "out day", "di ngu day", "toi out", "out nhe") {
		return true
	}
	if !containsAny(folded, "di day") {
		return false
	}
	return !containsAny(folded, "bang cach", "cach nao", "lam sao", "the nao", "duong nao")
}

func locationEntityQuestion(folded string) bool {
	return containsAny(folded, "npc", "boss", "skill", "ky nang", "item", "mon do", "vat pham",
		"shop", "cua hang", "xa phu", "nhan vat", "tai khoan", "map o dau",
		"map nao train", "train map nao", "map nao farm", "farm map nao")
}

func intentConfidence(intent Intent) uint8 {
	switch intent {
	case IntentInsult, IntentThanks, IntentApology, IntentGoodbye, IntentGreeting,
		IntentIdentity, IntentLocation, IntentActivity, IntentLevel, IntentFaction,
		IntentTeam, IntentPK, IntentTrade, IntentGameKnowledge:
		return 90
	case IntentCompliment, IntentLaughter, IntentHelp:
		return 75
	case IntentUnknownQuestion:
		return 65
	default:
		return 30
	}
}

func insultIntent(text, folded string) bool {
	rawWords := normalizeRawWords(text)
	if containsAny(rawWords,
		"cặc", "lồn", "địt mẹ", "đéo", "đĩ", "óc chó", "óc lợn", "đồ chó", "mày sủa", "sủa tiếp",
		"đồ ngu", "thằng ngu", "con ngu", "ngu thế", "ngu vậy", "phế vật", "rác rưởi",
		"mày ngu", "may ngu", "bot ngu", "bạn ngu", "ban ngu", "ngu như chó", "gà vãi",
		"khốn nạn", "mất dạy", "bố mày") {
		return true
	}
	switch folded {
	case "dm", "dmm", "vcl", "vl", "cc", "fuck", "shit":
		return true
	}
	if folded == "ngu" && rawWords == "ngu" {
		return true
	}
	return containsAny(folded,
		"dm", "dmm", "vcl", "fuck", "shit",
		"dit me", "du ma", "vai lon", "con lon", "lon me", "an cac", "thang cac",
		"oc cho", "oc lon", "do cho", "do ngu", "thang ngu", "con ngu", "ngu vl", "ngu nhu cho", "ga vai", "phe vat",
		"rac ruoi", "khon nan", "mat day")
}

func stripInsultLanguage(folded string) string {
	padded := " " + folded + " "
	for _, phrase := range []string{
		"dit me", "du ma", "vai lon", "con lon", "lon me", "an cac", "thang cac",
		"oc cho", "oc lon", "do cho", "do ngu", "thang ngu", "con ngu", "ngu the",
		"ngu vay", "ngu vl", "ngu nhu cho", "ga vai", "phe vat", "rac ruoi",
		"khon nan", "mat day", "may sua", "sua tiep", "bo may",
	} {
		padded = strings.ReplaceAll(padded, " "+phrase+" ", " ")
	}
	dropToken := func(token string) bool {
		switch token {
		case "dm", "dmm", "vcl", "vl", "cc", "fuck", "shit":
			return true
		default:
			return false
		}
	}
	words := strings.Fields(padded)
	kept := words[:0]
	for _, word := range words {
		if !dropToken(word) {
			kept = append(kept, word)
		}
	}
	return strings.Join(kept, " ")
}

func normalizeRawWords(text string) string {
	var builder strings.Builder
	builder.Grow(min(len(text), 256))
	space := true
	for _, char := range strings.ToLower(text) {
		if unicode.IsLetter(char) || unicode.IsDigit(char) {
			builder.WriteRune(char)
			space = false
		} else if !space {
			builder.WriteByte(' ')
			space = true
		}
		if builder.Len() >= 256 {
			break
		}
	}
	return strings.TrimSpace(builder.String())
}

func genericFollowup(text string) bool {
	folded := Normalize(text)
	return folded == "sao" || folded == "sao vay" || folded == "tai sao" ||
		folded == "the a" || folded == "vay a" || folded == "roi sao" ||
		folded == "con gi nua" || folded == "the nao"
}

func beginsAny(text string, prefixes ...string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}

func containsAny(text string, phrases ...string) bool {
	padded := " " + text + " "
	for _, phrase := range phrases {
		phrase = strings.TrimSpace(phrase)
		if phrase == "" {
			continue
		}
		if strings.Contains(padded, " "+phrase+" ") || strings.Contains(text, phrase) && strings.ContainsAny(phrase, ":)=") {
			return true
		}
	}
	return false
}

// Normalize is a bounded-match helper, not a display encoding conversion.
func Normalize(text string) string {
	var builder strings.Builder
	builder.Grow(min(len(text), 256))
	space := true
	for _, char := range strings.ToLower(text) {
		char = foldVietnamese(char)
		switch {
		case char == 0 || unicode.Is(unicode.Mn, char):
			continue
		case char >= 'a' && char <= 'z' || char >= '0' && char <= '9':
			builder.WriteRune(char)
			space = false
		default:
			if !space && builder.Len() < 256 {
				builder.WriteByte(' ')
				space = true
			}
		}
		if builder.Len() >= 256 {
			break
		}
	}
	return strings.TrimSpace(builder.String())
}

func foldVietnamese(char rune) rune {
	switch char {
	case 'à', 'á', 'ạ', 'ả', 'ã', 'â', 'ầ', 'ấ', 'ậ', 'ẩ', 'ẫ', 'ă', 'ằ', 'ắ', 'ặ', 'ẳ', 'ẵ':
		return 'a'
	case 'è', 'é', 'ẹ', 'ẻ', 'ẽ', 'ê', 'ề', 'ế', 'ệ', 'ể', 'ễ':
		return 'e'
	case 'ì', 'í', 'ị', 'ỉ', 'ĩ':
		return 'i'
	case 'ò', 'ó', 'ọ', 'ỏ', 'õ', 'ô', 'ồ', 'ố', 'ộ', 'ổ', 'ỗ', 'ơ', 'ờ', 'ớ', 'ợ', 'ở', 'ỡ':
		return 'o'
	case 'ù', 'ú', 'ụ', 'ủ', 'ũ', 'ư', 'ừ', 'ứ', 'ự', 'ử', 'ữ':
		return 'u'
	case 'ỳ', 'ý', 'ỵ', 'ỷ', 'ỹ':
		return 'y'
	case 'đ':
		return 'd'
	default:
		return char
	}
}

func ShortTopic(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	return TruncateUTF8(text, 72)
}

func TruncateUTF8(text string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(text) <= maxBytes {
		return text
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return strings.TrimSpace(text[:end])
}

func Fingerprint(parts ...string) uint64 {
	const (
		offset64 = uint64(14695981039346656037)
		prime64  = uint64(1099511628211)
	)
	hash := offset64
	for _, part := range parts {
		for index := 0; index < len(part); index++ {
			hash ^= uint64(part[index])
			hash *= prime64
		}
		hash ^= 0
		hash *= prime64
	}
	return hash
}
