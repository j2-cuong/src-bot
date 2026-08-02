-- ---------------------------------------------------------------------------
-- Cấp vật phẩm cho nhân vật Bot AI theo yêu cầu của tiến trình Go.
--
-- KÊNH MỘT CHIỀU. Yêu cầu đến từ FILE trong thư mục bot-control trên máy
-- server, không đến từ bất kỳ gói tin nào của client. Người chơi thật không có
-- cách nào kích hoạt được đường này: họ không ghi được file trên server, và
-- script cũng không đăng ký bất cứ lệnh, NPC hay vật phẩm nào để gọi tới nó.
--
-- Cài đặt (2 bước):
--   1. Chép file này vào  \script\botai\bot_item_grant.lua
--   2. Thêm vào CUỐI file \script\preload\preload_gs.lua dòng:
--        Require("\\script\\botai\\bot_item_grant.lua");
--
-- Không phải gọi Start() bằng tay: file tự đăng ký với ServerEvent ở cuối, nên
-- GameServer khởi động là chạy. Phải đặt sau dòng Require serverevent.lua
-- (dòng 9 của preload_gs.lua), thêm vào cuối file là an toàn.
--
-- Năm lớp bảo vệ, phòng khi file yêu cầu bị sai hoặc bị can thiệp:
--   1. Chỉ cấp các vật phẩm nằm trong danh sách trắng bên dưới.
--   2. Chỉ cấp cho tên nhân vật có trong danh bạ bot do tiến trình Go ghi ra.
--   3. Chỉ cấp khi tiến trình Go còn NHỊP TIM tươi cho nhân vật đó.
--   4. Chặn số lượng mỗi lần và nhịp cấp cho mỗi nhân vật.
--   5. Bỏ qua yêu cầu quá cũ và yêu cầu trùng id.
--
-- Vì sao cần lớp 3: kiểm tra theo TÊN NHÂN VẬT là chưa đủ. Nếu một người thật
-- đăng nhập vào chính tài khoản của bot, họ điều khiển đúng nhân vật có tên
-- trong danh bạ và script này không phân biệt được. Nhịp tim đóng lỗ đó: nó chỉ
-- được ghi khi tiến trình Go đang giữ phiên game, mà một tài khoản chỉ đăng
-- nhập được một lần — người thật vào thì bot bị đẩy ra, nhịp tim tắt.
-- ---------------------------------------------------------------------------

-- KHÔNG tạo biến global mới: script\preload.lua khoá _G lại, biến global chỉ
-- hợp lệ khi được khai báo sẵn trong setting\scripttable.txt. Vì vậy gắn vào
-- module Item đã có sẵn, đúng cách qiankunfulogic.lua dùng Item.tbQianKunFu.
Item.tbBotItemGrant = Item.tbBotItemGrant or {};
local tb = Item.tbBotItemGrant;

tb.szRequestFile  = "\\bot-control\\grants.tsv";
tb.szRosterFile   = "\\bot-control\\bot_roster.tsv";
tb.szDoneFile     = "\\bot-control\\grants_done.tsv";
tb.szOnlineFile   = "\\bot-control\\bot_online.tsv";

tb.nPollSeconds   = 3;      -- nhịp quét file yêu cầu
tb.nMaxCount      = 5;      -- số lượng tối đa mỗi lần cấp
tb.nMaxAgeSeconds = 300;    -- yêu cầu cũ hơn mức này bị bỏ
tb.nPerRoleCd     = 60;     -- giãn cách tối thiểu giữa hai lần cấp cho một nhân vật
tb.nRosterReload  = 60;     -- chu kỳ nạp lại danh bạ bot
tb.nHeartbeatMax  = 20;     -- nhịp tim cũ hơn mức này coi như phiên bot đã chết

-- Danh sách trắng vật phẩm được phép cấp. Khoá là "genre,detail,particular,level".
-- Hiện chỉ có Càn Khôn Phù loại 10 lần và 100 lần.
tb.tbAllowedItem = {
	["18,1,85,1"] = 1,
	["18,1,91,1"] = 1,
};

tb.tbProcessed   = tb.tbProcessed or {};   -- id yêu cầu đã xử lý
tb.tbLastGrant   = tb.tbLastGrant or {};   -- thời điểm cấp gần nhất theo tên nhân vật
tb.tbRoster      = tb.tbRoster or {};      -- danh bạ tên nhân vật bot
tb.tbOnline      = tb.tbOnline or {};      -- nhịp tim phiên game do Go ghi ra
tb.nRosterLoaded = 0;

-- Start bật bộ đếm giờ quét file yêu cầu. Gọi một lần lúc GameServer khởi động.
function tb:Start()
	if (self.nTimerId) then
		return 1;
	end
	self:LoadRoster();
	self:LoadProcessed();
	self.nTimerId = Timer:Register(self.nPollSeconds * Env.GAME_FPS, self.OnTimer, self);
	print("[BotItemGrant] da bat, quet moi "..self.nPollSeconds.."s");
	return 1;
end

-- Stop tắt bộ đếm giờ, dùng khi cần vô hiệu hoá tính năng mà không khởi động lại server.
function tb:Stop()
	if (self.nTimerId) then
		Timer:Close(self.nTimerId);
		self.nTimerId = nil;
	end
	return 1;
end

-- LoadRoster nạp danh bạ tên nhân vật bot do tiến trình Go ghi ra.
--
-- Đây là lớp bảo vệ quan trọng nhất: dù file yêu cầu có ghi tên nào đi nữa,
-- vật phẩm chỉ được cấp cho tên nằm trong danh bạ này.
function tb:LoadRoster()
	self.tbRoster    = {};
	self.nRosterLoaded = GetTime();
	local tbFile = KLib.LoadTabFile(self.szRosterFile);
	if (not tbFile) then
		return 0;
	end
	local nCount = 0;
	for nRow = 2, #tbFile do
		local szName = tbFile[nRow][1];
		if (szName and szName ~= "") then
			self.tbRoster[szName] = 1;
			nCount = nCount + 1;
		end
	end
	return nCount;
end

-- LoadProcessed nạp lại danh sách yêu cầu đã xử lý từ file done.
--
-- Bắt buộc phải có: nếu chỉ nhớ trong RAM thì mỗi lần GameServer khởi động lại,
-- mọi dòng còn sót trong file yêu cầu sẽ được cấp lại một lần nữa.
function tb:LoadProcessed()
	local tbFile = KLib.LoadTabFile(self.szDoneFile);
	if (not tbFile) then
		return 0;
	end
	local nCount = 0;
	for nRow = 2, #tbFile do
		local szRequestId = tbFile[nRow][1];
		if (szRequestId and szRequestId ~= "") then
			self.tbProcessed[szRequestId] = 1;
			nCount = nCount + 1;
		end
	end
	return nCount;
end

-- LoadOnline nạp bảng nhịp tim do tiến trình Go ghi ra.
function tb:LoadOnline()
	self.tbOnline = {};
	local tbFile = KLib.LoadTabFile(self.szOnlineFile);
	if (not tbFile) then
		return 0;
	end
	for nRow = 2, #tbFile do
		local szName = tbFile[nRow][1];
		local nSeen  = tonumber(tbFile[nRow][2]);
		if (szName and szName ~= "" and nSeen) then
			self.tbOnline[szName] = nSeen;
		end
	end
	return 1;
end

-- IsBotSessionAlive cho biết tiến trình Go có đang thực sự giữ phiên game của
-- nhân vật này hay không.
function tb:IsBotSessionAlive(szRoleName, nNow)
	local nSeen = (self.tbOnline or {})[szRoleName];
	if (not nSeen) then
		return 0;
	end
	if (nNow - nSeen > self.nHeartbeatMax) then
		return 0;
	end
	return 1;
end

-- OnTimer đọc file yêu cầu và xử lý những dòng chưa từng xử lý.
function tb:OnTimer()
	local nNow = GetTime();
	if (nNow - self.nRosterLoaded >= self.nRosterReload) then
		self:LoadRoster();
	end

	self:LoadOnline();
	-- Other GameServer processes may complete a request, so merge the shared
	-- done file before scanning the queue on every poll.
	self:LoadProcessed();

	local tbFile = KLib.LoadTabFile(self.szRequestFile);
	if (not tbFile) then
		return 1;
	end
	for nRow = 1, #tbFile do
		self:ProcessRow(tbFile[nRow], nNow);
	end
	return 1;
end

-- ProcessRow kiểm tra và thực hiện một dòng yêu cầu.
--
-- Định dạng 9 cột:
--   v1  requestId  roleName  genre  detail  particular  level  count  issuedAt
function tb:ProcessRow(tbRow, nNow)
	if (not tbRow or #tbRow < 9 or tbRow[1] ~= "v1") then
		return 0;
	end

	local szRequestId = tbRow[2];
	local szRoleName  = tbRow[3];
	local nGenre      = tonumber(tbRow[4]);
	local nDetail     = tonumber(tbRow[5]);
	local nParticular = tonumber(tbRow[6]);
	local nLevel      = tonumber(tbRow[7]);
	local nCount      = tonumber(tbRow[8]);
	local nIssuedAt   = tonumber(tbRow[9]);

	if (not szRequestId or szRequestId == "" or self.tbProcessed[szRequestId]) then
		return 0;   -- trùng id hoặc dòng hỏng
	end
	if (not szRoleName or szRoleName == "") then
		return 0;
	end
	if (not nGenre or not nDetail or not nParticular or not nLevel or not nCount or not nIssuedAt) then
		return 0;
	end

	-- Yêu cầu quá cũ: bỏ hẳn và đánh dấu đã xử lý để khỏi xét lại mỗi vòng.
	if (nNow - nIssuedAt > self.nMaxAgeSeconds or nIssuedAt - nNow > self.nMaxAgeSeconds) then
		self.tbProcessed[szRequestId] = 1;
		return 0;
	end

	-- Lớp 1: vật phẩm phải nằm trong danh sách trắng.
	local szKey = string.format("%d,%d,%d,%d", nGenre, nDetail, nParticular, nLevel);
	if (self.tbAllowedItem[szKey] ~= 1) then
		self.tbProcessed[szRequestId] = 1;
		print("[BotItemGrant] tu choi vat pham ngoai danh sach trang: "..szKey);
		return 0;
	end

	-- Lớp 2: tên nhân vật phải có trong danh bạ bot.
	if (self.tbRoster[szRoleName] ~= 1) then
		self.tbProcessed[szRequestId] = 1;
		print("[BotItemGrant] tu choi ten ngoai danh ba bot: "..szRoleName);
		return 0;
	end

	-- Lớp 3: tiến trình Go phải đang giữ phiên game của nhân vật này.
	-- Không đánh dấu đã xử lý: nhịp tim có thể tươi lại ở vòng sau, còn nếu
	-- người thật đang đăng nhập thì yêu cầu sẽ hết hạn theo nMaxAgeSeconds.
	if (self:IsBotSessionAlive(szRoleName, nNow) ~= 1) then
		return 0;
	end

	-- Lớp 4: chặn số lượng và nhịp cấp.
	if (nCount < 1 or nCount > self.nMaxCount) then
		self.tbProcessed[szRequestId] = 1;
		return 0;
	end
	local nLast = self.tbLastGrant[szRoleName] or 0;
	if (nNow - nLast < self.nPerRoleCd) then
		return 0;   -- chưa đánh dấu xử lý, để vòng sau xét lại
	end

	-- Nhân vật phải đang online TRÊN CHÍNH GameServer này. Nhiều GameServer cùng
	-- đọc một file; máy nào không có nhân vật đó thì bỏ qua, không đánh dấu, để
	-- máy đúng còn xử lý được.
	local nPlayerId = KGCPlayer.GetPlayerIdByName(szRoleName);
	if (not nPlayerId) then
		return 0;
	end
	local pPlayer = KPlayer.GetPlayerObjById(nPlayerId);
	if (not pPlayer) then
		return 0;
	end

	local nGiven = 0;
	for i = 1, nCount do
		local pItem = pPlayer.AddItem(nGenre, nDetail, nParticular, nLevel);
		if (pItem) then
			nGiven = nGiven + 1;
		end
	end

	self.tbProcessed[szRequestId] = 1;
	self.tbLastGrant[szRoleName]  = nNow;
	self:AppendDone(szRequestId, szRoleName, szKey, nGiven);
	print(string.format("[BotItemGrant] da cap %d/%d [%s] cho %s (req=%s)",
		nGiven, nCount, szKey, szRoleName, szRequestId));
	return 1;
end

-- AppendDone ghi lại yêu cầu đã xử lý để tiến trình Go biết mà dọn file.
--
-- Đây chỉ là thông tin phụ: cách xác nhận chính của bot vẫn là thấy vật phẩm
-- xuất hiện trong túi qua gói đồng bộ của game.
function tb:AppendDone(szRequestId, szRoleName, szItemKey, nGiven)
	if (not KFile.ReadTxtFile(self.szDoneFile)) then
		if (KFile.WriteFile(self.szDoneFile, "RequestId\tRoleName\tItem\tGiven\n") ~= 1) then
			return 0;
		end
	end
	local szLine = string.format("%s\t%s\t%s\t%d\n", szRequestId, szRoleName, szItemKey, nGiven);
	return KFile.AppendFile(self.szDoneFile, szLine);
end

-- Tự đăng ký chạy khi GameServer khởi động, theo đúng cách các module khác của
-- server đang dùng. Nhờ vậy việc cài chỉ còn chép file và thêm một dòng Require.
ServerEvent:RegisterServerStartFunc(tb.Start, tb);
