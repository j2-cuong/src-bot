package gamestate

import (
	"fmt"
	"time"
)

// mysqlConfig gom tham số DSN của go-sql-driver/mysql cho DB state.
type mysqlConfig struct {
	user    string
	passwd  string
	addr    string
	name    string
	timeout time.Duration
}

// dsn dựng DSN. Time luôn parse về UTC để mọi so sánh thời gian nhất quán
// bất kể múi giờ máy chạy bot; ngày (day) do tầng trên quyết định theo giờ
// server rồi truyền xuống dưới dạng chuỗi.
func (config mysqlConfig) dsn() string {
	return fmt.Sprintf(
		"%s:%s@tcp(%s)/%s?parseTime=true&loc=UTC&timeout=%s&readTimeout=%s&writeTimeout=%s&allowNativePasswords=true",
		config.user, config.passwd, config.addr, config.name,
		durationMillis(config.timeout), durationMillis(config.timeout), durationMillis(config.timeout))
}

func durationMillis(value time.Duration) string {
	return fmt.Sprintf("%dms", value.Milliseconds())
}
