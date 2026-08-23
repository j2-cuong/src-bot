# Session memory - 2026-08-23

## Trang thai ban giao

- Workspace: `D:\Soucre\dev_kiemthe\src-bot`
- Server/Lua: `D:\Soucre\dev_kiemthe\server`
- Toan bo thay doi dang nam trong Git la do Codex/agent thuc hien, khong phai nguoi dung sua. Khong revert.
- Da `gofmt` tat ca file Go dang sua va `git diff --check` sach.
- Da build diagnostic thanh cong bang `build\build-loginprobe.bat` luc 22:44 ngay 2026-08-23.
- Artifact: `build\bot-platform-diagnostic\loginprobe.exe`
- SHA256: `4b29b5b3ef71d9936ada8eec0d1ea3d096399c24cd1411e88f58255be66b38131`
- `loginprobe.exe --help` chay thanh cong, exit code 0.
- Package server da doi chieu checksum thanh cong 59 file.
- `bot_operations.lua` va `player.lua` deu co trong package `build\bot-platform-diagnostic\Sever`.
- Lich da duoc nang len revision 13. World Boss 22:30 sinh cua so: drain 22:31, reserve 22:32, admission den 22:34, ket thuc 23:00.

## Rang buoc bat buoc

- Khong tao `test.go`; nguoi dung test thuc te.
- Khong spam/click NPC. Nghiep vu NPC su kien phai call truc tiep qua server/Lua.
- Moi Lua/server file sua phai duoc khai bao day du trong `build\build-loginprobe.bat` de build/copy/checksum cho GS/GC.
- Aura ho tro chien dau phai luon bat sau khi cong diem; tuyet doi khong gui aura ID 0.
- Bot chua du profile thi khong duoc vao event, Du Long hoac train.
- Profile toi thieu: do co ban day du va cuong hoa +8, mon phai/he phai, phi phong, tran phap, mat tich co ban, skill/cong diem hoan tat.
- Neu lo gio su kien vi dang hoan thien profile thi bo qua su kien do, chi tham gia su kien ke tiep.
- Train chi la viec nen khi profile da hoan chinh, Du Long trong ngay da terminal va khong co su kien/cong viec uu tien.
- Trong su kien PK khong dung Can Khon Phu; tap hop bang Truyen Tong Phu/logic server phu hop.
- Khi thanh vien chet: uu tien quay lai doi truong. Khi doi truong chet: team dung lai PK, doi truong tu quay lai vi tri team.
- Skill PK phai thi trien ngay khi co muc tieu, khong cho 10 giay sau moi danh ( trừ các skill cần thời gian hồi chiêu như của Minh Giáo Kiếm, Côn Lôn ...).

## Cac thay doi dang co trong source

