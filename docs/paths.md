# Đường dẫn cố định

Mọi tài liệu khác trỏ về đây. **Không mô tả lại vị trí thư mục ở chỗ khác.**

## Gốc

| Ký hiệu | Đường dẫn tuyệt đối |
|---|---|
| `$ROOT` | `D:\Soucre\dev_kiemthe` |
| `$BOT` | `D:\Soucre\dev_kiemthe\src-bot` |
| `$CLIENT` | `D:\Soucre\dev_kiemthe\Client` |
| `$SERVER` | `D:\Soucre\dev_kiemthe\Sever` |
| `$GS` | `D:\Soucre\dev_kiemthe\Sever\Gameserver` |
| `$OLDSRC` | `D:\Soucre\dev_kiemthe\src-bot\old_src` |

Lưu ý: thư mục server tên `Sever` (thiếu chữ `r`). Đó là tên thật của triển khai, code bot hard-code theo nó — không sửa.

## Mã nguồn bot

| Nội dung | Đường dẫn |
|---|---|
| Module Go | `$BOT\bot-platform` |
| Executable chính | `$BOT\bot-platform\tools\loginprobe` |
| Bảng kích thước protocol hiện tại | `$BOT\bot-platform\tools\loginprobe\gsprotocol.go` |
| Lớp mã hoá frame | `$BOT\bot-platform\tools\loginprobe\secure.go` |
| Vòng đăng nhập + giữ phiên | `$BOT\bot-platform\tools\loginprobe\main.go` |
| Quản lý worker | `$BOT\bot-platform\tools\loginprobe\controller.go` |
| Packet Bishop | `$BOT\bot-platform\bot-runtime\bishop` |
| Script build | `$BOT\build\build-loginprobe.bat` |
| Artifact triển khai | `$BOT\build\bot-platform` |
| Lua triển khai GS/GC | `$BOT\build\bot-platform\Sever` |
| Công cụ giải nén map | `$BOT\bot-platform\tools\mapextract\extract-map-paks.ps1` |
| Công cụ kiểm tra native path | `$BOT\bot-platform\tools\nativepathcheck` |

## Source game gốc (tham khảo)

| Nội dung | Đường dẫn |
|---|---|
| Số hiệu protocol (`enum`) | `$OLDSRC\gameworld\include\protocol\kprotocoldef.h` |
| Struct protocol (`#pragma pack(1)`) | `$OLDSRC\gameworld\include\protocol\kprotocol.h` |
| Bảng kích thước chuẩn | `$OLDSRC\gameworld\include\protocol\kprotocolsizeinit.h` |
| Xử lý protocol phía server | `$OLDSRC\gameworld\coregroup\protocol\kprotocolmgr.cpp` |
| Gửi lệnh phía client | `$OLDSRC\gameworld\coregroup\protocol\kprotocol.cpp` |
| Tổ đội (server) | `$OLDSRC\gameworld\coregroup\community\kplayerteammanager_gs.cpp` |
| Tổ đội (client) | `$OLDSRC\gameworld\coregroup\community\kplayerteammanager_client.cpp` |
| Di chuyển + sync NPC | `$OLDSRC\gameworld\coregroup\framework\knpc.cpp` |
| Region, vật cản, kích hoạt | `$OLDSRC\gameworld\coregroup\framework\kregion.cpp` |
| Chuyển đổi toạ độ | `$OLDSRC\gameworld\coregroup\framework\ksubworld.cpp` |
| Định nghĩa vật cản | `$OLDSRC\gameworld\coregroup\include\scene\obstacledef.h` |
| Định dạng file region | `$OLDSRC\gameworld\coregroup\include\scene\scenedatadef.h` |
| A* (chỉ client) | `$OLDSRC\gameworld\coregroup\include\pathfinder\kpathfinder.h` |

## Dữ liệu server đang chạy

| Nội dung | Đường dẫn |
|---|---|
| Danh sách map (TSV) | `$GS\setting\map\maplist.txt` |
| Danh sách map (INI) | `$GS\setting\map\maplist.ini` |
| NPC từng map | `$GS\setting\map\map_info\<InfoFile>\info.txt` |
| Ô bẫy sang map khác | `$GS\setting\map\map_info\<InfoFile>\trap\to_<đích>.txt` (2 cột TRAPX/TRAPY, toạ độ MPS) |
| Địa hình đã giải nén | `$GS\map_publish\<ResName>\v_<Y>\<X>_region_s.dat` |
| Địa hình đóng gói | `$GS\pak\map_publish_s.pak` |
| Chỉ mục pak (text) | `$GS\pak\map_publish_s.pak.txt` |
| Phạm vi region của map | `$GS\map_publish\<ResName>.wor` |
| Hàng đợi lệnh Lua | `$GS\bot-control\commands_gs_<id>.tsv` |
| Log GameServer | `$GS\log` |

## Dữ liệu địa hình của bot

Sinh một lần bằng `tools/mapextract/extract-map-paks.ps1` rồi `tools/mapdb`; runtime chỉ đọc file cuối cùng.

| Nội dung | Đường dẫn |
|---|---|
| Tài sản đã trích xuất | `build\map-assets-extracted\` |
| Danh sách map id được phép | `build\map-assets-extracted\manifest\selected-map-ids.tsv` |
| `path.txt` theo tài nguyên | `build\map-assets-extracted\client-named\map_publish\<ResName>\path.txt` |
| `region_s.dat` theo tài nguyên | `build\map-assets-extracted\server\map_publish\<ResName>\v_<Y>\<X>_region_s.dat` |
| File bot đọc lúc chạy | `build\bot-platform\mapdata.db` (cạnh `loginprobe.exe`) |

```powershell
cd bot-platform
go run ./tools/mapdb -assets ..\build\map-assets-extracted -gs "$GS" -out ..\build\bot-platform\mapdata.db
```

## Client

| Nội dung | Đường dẫn |
|---|---|
| Executable | `$CLIENT\Game.exe` |
| Địa hình bản client | `$CLIENT\pak\map_publish_c.pak` |
| Lưới tìm đường gốc | trong pak trên: `map_publish\<ResName>\path.txt` |
| Script giao diện | `$CLIENT\script` |
| Cấu hình | `$CLIENT\config.ini` |

## Ghidra

| Nội dung | Đường dẫn |
|---|---|
| Cài đặt Ghidra | `$ROOT\Ghidra` |
| Cầu nối MCP | `$ROOT\GhidraMCP-release-1-4\bridge_mcp_ghidra.py` |
| Project chính | `$ROOT\GS.gpr` |
| Project phụ | `$ROOT\KiemThe.gpr` |

Binary đã phân tích sẵn trong `GS.gpr`:

| Chương trình | Là gì |
|---|---|
| `GS1.exe` | GameServer — nguồn để đối chiếu protocol và logic server |
| `Game.exe` | Client — nguồn để đối chiếu logic gửi packet |
| `GC.exe` | GameCenter |
| `kg_paysys.exe` | Hệ thống thanh toán |

`KiemThe.gpr` chỉ có `GC.exe`; dùng `GS.gpr` là chính.
