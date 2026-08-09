# Chạy soak có bằng chứng

`start-loginprobe-soak.bat` là profile quan sát dành cho test thực tế. Profile này
không bật packet payload hoặc capture nhị phân; nó giữ log summary cho toàn fleet,
detail cho tối đa 8 phiên được cấp slot và rotate mọi file theo quota.

## Trước khi chạy

1. Build lại để `start-loginprobe-soak.bat` và `loginprobe-supervisor.ps1` nằm cạnh
   `loginprobe.exe`.
2. Dừng fleet cũ có kiểm soát. Soak mới từ chối nhận process đang chạy sẵn vì không
   thể chứng minh process cũ đã kế thừa ENV/thư mục log nào.
3. Kiểm tra cấu hình mà không start worker:

```bat
start-loginprobe-soak.bat -ValidateOnly
```

## Chạy

```bat
start-loginprobe-soak.bat
```

Có thể đặt nhãn trước khi chạy; không dùng lại nhãn cũ:

```bat
set BOT_SOAK_RUN_ID=canary-030-bot-lan-01
start-loginprobe-soak.bat
```

Mỗi lượt nằm trong `soak-runs\<run-id>`:

- `run-manifest.json`: hash binary và cấu hình hiệu lực đã che bí mật, máy chạy,
  shard, cổng, đường dẫn và quota rotation.
- `fleet-supervisor.log`: start/restart/backoff, cảnh báo RAM/CPU và trạng thái fleet.
- `fleet-metrics.csv`: RAM/CPU hệ thống và tổng worker.
- `observed-process-metrics.csv`: RAM/CPU của Gameserver, Gamecenter, Bishop,
  Goddess và S3Relay; đổi danh sách bằng `BOT_SOAK_OBSERVED_PROCESSES` nếu tên EXE khác.
- `shard-XX-of-YY\bots*.log`: task/runtime/network log theo shard.
- `shard-XX-of-YY\resource-metrics*.csv`: CPU/RAM/handle/thread theo shard.
- `shard-XX-of-YY\worker-stderr*.log`: lỗi ngoài structured bot log, có rotation.

Profile mặc định lấy metric mỗi 5 giây, network summary mỗi 15 giây, tắt console
botlog để giảm IO terminal và giới hạn runtime log toàn fleet ở 512 MB. Profile
đặt trần riêng theo GS là 480 packet/giây: với phân lane hiện tại, combat cộng flex
có khoảng 360 packet/giây, đủ cho combat budget 300/giây mà vẫn giữ trần fleet
600/giây. Không sửa `BOT_CAPTURE_PHASE6=false` trong soak thường; chỉ bật capture
cho một test-case hẹp, có slot và quota riêng.

## Nâng tải theo tầng

Chỉ nâng tầng khi tầng trước không chạm điều kiện dừng và log/metric đã được lưu đủ:

1. 30 bot trong 10 phút: xác nhận login, state/task/FSM, network summary và rotation.
2. 100 bot trong 15 phút: kiểm tra save, reconnect, throttle và xu hướng RAM.
3. 200 bot trong 20 phút: kiểm tra CPU/RAM GS, fleet và từng shard dưới tải thật.
4. 300 bot trong 30 phút: cùng GameServer, cùng map và combat thật để đo fan-out,
   packet budget, LostFps và save pressure ở kịch bản xấu nhất.

Không coi một tầng là “pass” chỉ vì process còn sống. Chưa chạy tải thật thì chỉ có
thể kết luận profile/collector hợp lệ, không thể kết luận logic hay sức tải đã pass.

## Điều kiện dừng và giữ bằng chứng ngay

- Gameserver/Gamecenter/Goddess hoặc worker thoát, restart hay tạo dump.
- `SavePlayerData fail`, `SaveData TimeOut` hoặc save/result lỗi tăng thành một đợt.
- `GS_PROTOCOL_FAIL_CLOSED`, protocol anomaly hoặc framing lỗi lặp lại.
- `BOT_LOG_BACKPRESSURE dropped=` hoặc `BOT_LOG_PIPELINE_SUMMARY dropped=` lớn hơn 0:
  log không còn phản ánh đầy đủ lượt chạy.
- `SOAK_SESSION_END`, recovery hoặc reconnect tăng đồng loạt trong một cửa sổ ngắn.
- Working set/private memory tăng liên tục qua nhiều cửa sổ, không trở lại plateau.
- `PACKET_CIRCUIT_BREAKER_OPEN`, throttle/drop lane combat tăng kéo dài hoặc bot mất nhịp đánh.
- RAM trống chạm reserve, GS LostFps tăng liên tục hoặc CPU hệ thống bão hòa kéo dài.

Khi dừng, giữ nguyên toàn bộ thư mục run. Đồng thời sao chép log native của
Gameserver/Gamecenter/Goddess và crash dump/call stack nếu có; bot log không thay thế
được bằng chứng native khi server crash.

## Tổng hợp nhanh sau mỗi tầng

Chạy trong thư mục cạnh `loginprobe.exe`, thay `<run-id>` bằng manifest tương ứng:

```powershell
$run = Resolve-Path ".\soak-runs\<run-id>"
$botLogs = @(Get-ChildItem -LiteralPath $run -Recurse -File -Filter 'bots*.log')

# Đếm mọi event có cấu trúc để thấy task/test-case nào thực sự đã chạy.
Get-Content -LiteralPath $botLogs.FullName -Encoding UTF8 |
  ForEach-Object { if ($_ -match '^ts=\S+\s+(?<event>[A-Z0-9_]+)') { $matches.event } } |
  Group-Object | Sort-Object Count -Descending |
  Select-Object Count, Name | Format-Table -AutoSize

# Task/FSM và các cạnh trạng thái audit.
Select-String -LiteralPath $botLogs.FullName -Pattern 'TASK_STATE_CHANGE|TASK_FSM_STATE_CHANGE|TASK_FAILED|FAILED_SAFE|FAILED_RETRYABLE|ORG_|TEAM_|KIN_|TONG_' |
  Set-Content -Encoding UTF8 (Join-Path $run 'summary-task-fsm.log')

# Backpressure, queue/log drop, packet throttle và circuit breaker.
Select-String -LiteralPath $botLogs.FullName -Pattern 'BOT_LOG_BACKPRESSURE|BOT_LOG_PIPELINE_SUMMARY|dropped=[1-9]|PACKET_CIRCUIT_BREAKER_OPEN|THROTTL|BACKPRESSURE|QUEUE_' |
  Set-Content -Encoding UTF8 (Join-Path $run 'summary-backpressure.log')

# Network/reconnect/session end theo endpoint và nguyên nhân.
Select-String -LiteralPath $botLogs.FullName -Pattern 'SOAK_NETWORK_SUMMARY|SOAK_SESSION_END|BOT_SESSION_RECOVERY|RECONNECT|GS_PROTOCOL_FAIL_CLOSED' |
  Set-Content -Encoding UTF8 (Join-Path $run 'summary-network-reconnect.log')
```

Ba file `summary-*.log` là chỉ mục để đọc nhanh, không được thay thế hoặc xóa log gốc.
Đối chiếu timestamp của chúng với `fleet-metrics.csv`, `observed-process-metrics.csv`,
`resource-metrics.csv` và log native server trước khi kết luận nguyên nhân.
