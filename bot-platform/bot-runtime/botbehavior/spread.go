package botbehavior

import (
	"math"
	"math/rand"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

// Spreader tách bot ra khỏi chỗ đứng chung ngay khi vừa vào map.
//
// Vấn đề nó giải: mọi nhân vật mới xuất hiện ở đúng một toạ độ
// ($GS\script\player\playerevent.lua:172), và mọi bot dịch chuyển tới cùng một
// chỗ cũng vậy — gọi 20 bot lên là 20 nhân vật chồng khít lên nhau. Chồng nhau
// không chỉ xấu: nhìn log toạ độ không phân biệt được con nào với con nào, và
// mọi bot đều nằm trong cùng một region nên tải dồn vào đúng một chỗ.
//
// Cách chọn chỗ: mỗi bot lấy MỘT ô cố định trong đội hình lục giác, đánh số theo
// STT của nhân vật trong bảng tài khoản. Đây là điểm khác quan trọng so với
// "mỗi bot đi lệch một đoạn ngẫu nhiên": STT liên tục và duy nhất nên hai bot
// không bao giờ chọn trúng nhau, còn ngẫu nhiên thì với 20 bot trên một vòng
// tròn nhỏ, trùng chỗ là chuyện thường và bot sẽ chồng lại đúng như cũ.
//
// Chạy MỘT LẦN cho mỗi lần vào map, và chỉ khi bot không bám theo đội trưởng —
// lúc bám theo thì Follower đã tự giãn hàng ngang bằng FollowSpacing.
type Spreader struct {
	config Config
	log    *botlog.Logger
	world  *gsworld.World
	mover  *Mover
	random *rand.Rand

	// armed là true khi còn phải tản; đặt lại mỗi lần đổi map.
	armed bool
	// since là lúc được lên nòng, dùng để bỏ cuộc khi mãi không biết mình ở đâu.
	since time.Time
	moves int
}

// NewSpreader tạo bộ tản đội hình.
func NewSpreader(config Config, log *botlog.Logger, world *gsworld.World,
	mover *Mover, random *rand.Rand) *Spreader {

	return &Spreader{
		config: config,
		log:    log,
		world:  world,
		mover:  mover,
		random: random,
		armed:  true,
	}
}

// OnMapChanged lên nòng lại sau khi đổi map.
//
// Đổi map là lúc dễ chồng nhau nhất sau lúc đăng nhập: cả đội cùng dịch chuyển
// thì server thả tất cả xuống đúng một toạ độ.
func (s *Spreader) OnMapChanged(now time.Time) {
	if s == nil {
		return
	}
	s.armed = true
	s.since = time.Time{}
}

// Tick gửi bot tới ô của nó trong đội hình. Trả về true khi còn đang lo việc
// này, để nơi gọi đừng cho bot đi lang thang cùng lúc.
func (s *Spreader) Tick(now time.Time) bool {
	if s == nil || !s.armed {
		return false
	}
	if s.since.IsZero() {
		s.since = now
	}
	// Đang đi dở thì để đi cho xong — kể cả khi đó là chặng tản của chính mình.
	if s.mover.Busy() {
		return true
	}

	self, ok := s.world.Self()
	if !ok {
		if now.Sub(s.since) < s.config.SpreadReadyTimeout {
			return true
		}
		s.log.Debug("SPREAD_SKIP", "reason", "no_self_position")
		s.armed = false
		return false
	}

	// Chốt sổ trước khi gửi lệnh: dù đi được hay không thì cũng chỉ thử một lần
	// cho mỗi lần vào map. Thử lại một chỗ mà địa hình không cho đứng chỉ tạo
	// vòng lặp, và đứng sai chỗ một chút không đáng để đánh đổi.
	s.armed = false

	mapSlot := s.mapSlot()
	offsetX, offsetY := s.offset(mapSlot)
	if offsetX == 0 && offsetY == 0 {
		s.log.Debug("SPREAD_SKIP", "reason", "center_slot", "slot", mapSlot,
			"catalog_slot", s.config.SpreadSlot, "home_map_id", s.config.HomeMapID)
		return false
	}
	target := mapdata.Point{
		X: self.Position.X + int32(math.Round(offsetX)),
		Y: self.Position.Y + int32(math.Round(offsetY)),
	}
	s.log.Event("SPREAD_MOVE",
		"slot", mapSlot, "catalog_slot", s.config.SpreadSlot,
		"home_map_id", s.config.HomeMapID,
		"from_x", self.Position.X, "from_y", self.Position.Y,
		"to_x", target.X, "to_y", target.Y)
	// keepMounted = false: đây là chặng đứng vào chỗ rồi ở yên, không phải đang
	// đuổi theo ai.
	if !s.mover.GoTo(now, target, false) {
		s.log.Debug("SPREAD_SKIP", "reason", "no_path")
		return false
	}
	s.moves++
	return true
}

// Moves trả về số lần đã tản, dùng cho log định kỳ.
func (s *Spreader) Moves() int {
	if s == nil {
		return 0
	}
	return s.moves
}

// offset trả về độ lệch MPS so với chỗ vừa xuất hiện.
//
// Đội hình là các vòng lục giác quanh tâm: vòng 0 đúng một chỗ (tâm), vòng r có
// 6r chỗ trên bán kính r * SpreadSpacing. Nhờ vậy bán kính chỉ lớn theo CĂN của
// số bot — 300 bot nằm gọn trong 10 vòng — thay vì kéo dài mãi ra như khi rải
// tất cả lên một vòng tròn duy nhất.
func (s *Spreader) offset(slot int) (x, y float64) {
	spacing := s.config.SpreadSpacing
	if spacing <= 0 {
		return 0, 0
	}
	// Không có STT thì không có cách nào chia chỗ cho khỏi đụng nhau; lệch ngẫu
	// nhiên vẫn hơn đứng chồng khít.
	if slot <= 0 {
		return randomRingOffset(s.random, spacing)
	}
	return hexOffset(slot, spacing)
}

func (s *Spreader) mapSlot() int {
	// The compact ordinal is unique only inside the configured home map. When
	// several home-map groups meet elsewhere, keep the fleet-wide slot so two
	// characters from different groups cannot be assigned the same cell.
	if s.world != nil && s.config.HomeMapID > 0 &&
		s.world.MapTemplateID() == s.config.HomeMapID && s.config.SpreadMapSlot > 0 {
		return s.config.SpreadMapSlot
	}
	return s.config.SpreadSlot
}

// hexOffset trả về độ lệch MPS của "slot" (đếm từ 1) trong đội hình lục giác
// quanh một tâm, spacing MPS giữa hai vòng liền kề. Dùng chung giữa Spreader
// (tản khỏi điểm hồi sinh) và Mover (tụ tập quanh NPC tiệm khi đi lang thang),
// để hai hệ thống khác nhau vẫn không bao giờ xếp hai bot chồng lên nhau.
//
// STT đếm từ 1, đội hình đếm từ 0: nhân vật đầu bảng đứng ngay tâm.
func hexOffset(sequenceSlot int, spacing float64) (x, y float64) {
	slot := sequenceSlot - 1
	if slot <= 0 {
		return 0, 0
	}
	ring, index := hexRing(slot)
	angle := 2 * math.Pi * float64(index) / float64(6*ring)
	radius := spacing * float64(ring)
	return radius * math.Cos(angle), radius * math.Sin(angle)
}

// randomRingOffset lùi về một điểm ngẫu nhiên quanh tâm khi không có STT để
// chia chỗ tất định.
func randomRingOffset(random *rand.Rand, spacing float64) (x, y float64) {
	angle := random.Float64() * 2 * math.Pi
	radius := spacing * (1 + random.Float64()*2)
	return radius * math.Cos(angle), radius * math.Sin(angle)
}

// hexRing đổi số thứ tự chỗ thành (vòng thứ mấy, chỗ thứ mấy trong vòng).
//
// Vòng r bắt đầu ở chỗ số 1 + 3r(r-1) và có 6r chỗ. Chỉ gọi với slot > 0.
func hexRing(slot int) (ring, index int) {
	ring = 1
	for {
		start := 1 + 3*ring*(ring-1)
		count := 6 * ring
		if slot < start+count {
			return ring, slot - start
		}
		ring++
	}
}
