-- Typed bot-only server operations. This bridge is intentionally separate
-- from bot_item_grant.lua so existing grants and cooldowns do not change.
Require("\\script\\item\\function\\repairequip.lua");
Require("\\script\\iDoctor\\BuaCuongHoa\\RutCuongHoa.lua");

Item.tbBotOperations = Item.tbBotOperations or {};
local tb = Item.tbBotOperations;

tb.szRequestFile = "\\bot-control\\bot_ops.tsv";
tb.szDoneFile = "\\bot-control\\bot_ops_done.tsv";
tb.szRosterFile = "\\bot-control\\bot_ops_roster.tsv";
tb.szPolicyFile = "\\bot-control\\bot_ops_policy.tsv";
tb.szOnlineFile = "\\bot-control\\bot_ops_online.tsv";
tb.szDailyFile = "\\bot-control\\bot_ops_daily.tsv";
tb.szEffectFile = "\\bot-control\\bot_ops_effects.tsv";
tb.szCraftBuySellFile = "\\setting\\shop\\buysell.txt";
tb.szCraftGoodsFile = "\\setting\\shop\\goods.txt";
tb.szCraftStuffFile = "\\setting\\item\\001\\other\\stuffitem.txt";
tb.szCraftBuySellFallback = "\\bot-data\\shop\\buysell.txt";
tb.szCraftGoodsFallback = "\\bot-data\\shop\\goods.txt";
tb.szCraftStuffFallback = "\\bot-data\\item\\stuffitem.txt";

tb.nPollSeconds = 3;
tb.nMaxPerPoll = 8;
tb.nMaxWorkPerPoll = 32;
tb.nMaxAgeSeconds = 300;
tb.nHeartbeatMax = 20;
tb.nHeartbeatFutureSkew = 5;
tb.nRosterReload = 60;
tb.nLedgerReload = 15;
tb.nLedgerRetention = 3600;
tb.nDailyAmount = 22500;
tb.nMaxItemCount = 16;
tb.nMaxExchangeBatches = 8;
tb.nMaxMoneyTarget = 2147483647;
tb.nEarnReason = 102;
tb.nKimTeLevel = 3;
tb.nKimTeCapacity = 10000;
tb.EFFECT_PHASE_AUTHORIZED = 0;
tb.EFFECT_PHASE_MUTATION_INTENT = 10;
tb.EFFECT_PHASE_INPUT_APPLIED = 20;
tb.EFFECT_PHASE_OUTPUT_INTENT = 30;
tb.EFFECT_PHASE_OUTPUT_APPLIED = 40;
tb.EFFECT_PHASE_QUOTA_APPLIED = 50;
tb.EFFECT_PHASE_DONE = 100;

tb.tbProcessed = tb.tbProcessed or {};
tb.tbRoster = tb.tbRoster or {};
tb.tbOnline = tb.tbOnline or {};
tb.tbDailyBase = tb.tbDailyBase or {};
tb.tbDailyMemberDone = tb.tbDailyMemberDone or {};
tb.tbDailyTeamDone = tb.tbDailyTeamDone or {};
tb.tbEffects = tb.tbEffects or {};
tb.tbPendingEffects = tb.tbPendingEffects or {};
tb.tbRoleInFlight = tb.tbRoleInFlight or {};
tb.tbRuntimeFailed = tb.tbRuntimeFailed or {};
tb.nRuntimeRevision = 3;
tb.nRosterLoaded = 0;
tb.nLedgerLoaded = 0;

function tb:Start()
	if (self.nTimerId and self.nStartedRevision == self.nRuntimeRevision) then
		return 1;
	end
	if (self.nTimerId) then
		Timer:Close(self.nTimerId);
		self.nTimerId = nil;
	end
	self:LoadRoster();
	self:LoadPolicy();
	self:LoadProcessed(GetTime());
	self:LoadDaily();
	self:LoadEffects(GetTime());
	if (self:LoadCraftShopCatalog() ~= 1) then
		print("[BotOperations] craft catalog disabled: "..(self.szCraftCatalogError or "unknown"));
	end
	self.nLedgerLoaded = GetTime();
	self.nTimerId = Timer:Register(self.nPollSeconds * Env.GAME_FPS, self.OnTimer, self);
	self.nStartedRevision = self.nRuntimeRevision;
	print("[BotOperations] enabled, poll="..self.nPollSeconds.."s");
	return 1;
end

function tb:Stop()
	if (self.nTimerId) then
		Timer:Close(self.nTimerId);
		self.nTimerId = nil;
	end
	return 1;
end

function tb:LoadRoster()
	self.tbRoster = {};
	self.nRosterLoaded = GetTime();
	local tbFile = KLib.LoadTabFile(self.szRosterFile);
	if (not tbFile) then
		return 0;
	end
	local nCount = 0;
	for nRow = 2, #tbFile do
		local szName = tbFile[nRow][1];
		local nTeam = tonumber(tbFile[nRow][2]);
		local nPosition = tonumber(tbFile[nRow][3]);
		local szSessionToken = tbFile[nRow][4];
		if (szName and szName ~= "" and nTeam and nTeam > 0 and nPosition and
			nPosition >= 1 and nPosition <= 6 and self:IsValidSessionToken(szSessionToken)) then
			self.tbRoster[szName] = {
				nTeam = nTeam, nPosition = nPosition, szSessionToken = szSessionToken,
			};
			nCount = nCount + 1;
		end
	end
	return nCount;
end

function tb:LoadPolicy()
	local nTransferThreshold = 0;
	local tbFile = KLib.LoadTabFile(self.szPolicyFile);
	if (not tbFile) then
		self.nEnhanceTransferRechargeThreshold = 0;
		return 0;
	end
	for nRow = 2, #tbFile do
		local szKey = tbFile[nRow][1];
		local nValue = tonumber(tbFile[nRow][2]);
		if (szKey == "EnhanceTransferRechargeThreshold" and nValue and nValue > 0) then
			nTransferThreshold = nValue;
		elseif (szKey == "DailyResourceAmount" and nValue == 22500) then
			self.nDailyAmount = nValue;
		end
	end
	self.nEnhanceTransferRechargeThreshold = nTransferThreshold;
	return 1;
end

function tb:GetEnhanceTransferRechargeThreshold()
	self:LoadPolicy();
	return self.nEnhanceTransferRechargeThreshold or 0;
end

function tb:LoadTabFileWithFallback(szPrimary, szFallback)
	local tbFile = KLib.LoadTabFile(szPrimary);
	if (not tbFile) then
		tbFile = KLib.LoadTabFile(szFallback);
	end
	return tbFile;
end

function tb:BuildTabHeader(tbRow)
	local tbHeader = {};
	for nIndex, szName in ipairs(tbRow or {}) do
		szName = string.gsub(szName or "", "^\239\187\191", "");
		if (szName ~= "") then
			tbHeader[szName] = nIndex;
		end
	end
	return tbHeader;
end

function tb:IsValidSessionToken(szToken)
	return type(szToken) == "string" and string.len(szToken) == 32 and
		string.match(szToken, "^[0-9a-f]+$") ~= nil;
end

function tb:CraftTemplateKey(nGenre, nDetail, nParticular, nLevel)
	return string.format("%d:%d:%d:%d", nGenre, nDetail, nParticular, nLevel);
end

function tb:LoadCraftShopCatalog()
	self.nCraftCatalogLoaded = -1;
	self.tbCraftShopGoods = nil;
	self.szCraftCatalogError = "craft_catalog_unavailable";
	local tbStuffFile = self:LoadTabFileWithFallback(
		self.szCraftStuffFile, self.szCraftStuffFallback);
	local tbGoodsFile = self:LoadTabFileWithFallback(
		self.szCraftGoodsFile, self.szCraftGoodsFallback);
	local tbBuySellFile = self:LoadTabFileWithFallback(
		self.szCraftBuySellFile, self.szCraftBuySellFallback);
	if (not tbStuffFile or not tbStuffFile[1] or not tbGoodsFile or not tbGoodsFile[1] or
		not tbBuySellFile or not tbBuySellFile[1]) then
		return 0;
	end

	local tbStuffHeader = self:BuildTabHeader(tbStuffFile[1]);
	local tbGoodsHeader = self:BuildTabHeader(tbGoodsFile[1]);
	local tbBuySellHeader = self:BuildTabHeader(tbBuySellFile[1]);
	for _, szColumn in ipairs({ "Genre", "DetailType", "ParticularType", "Level", "Price" }) do
		if (not tbStuffHeader[szColumn]) then
			self.szCraftCatalogError = "craft_stuff_header_invalid";
			return 0;
		end
	end
	for _, szColumn in ipairs({ "Id", "Genre", "DetailType", "ParticularType", "Level" }) do
		if (not tbGoodsHeader[szColumn]) then
			self.szCraftCatalogError = "craft_goods_header_invalid";
			return 0;
		end
	end
	if (not tbBuySellHeader.ShopId) then
		self.szCraftCatalogError = "craft_shop_header_invalid";
		return 0;
	end

	local tbPrices = {};
	for nRow = 2, #tbStuffFile do
		local tbData = tbStuffFile[nRow];
		local nGenre = tonumber(tbData[tbStuffHeader.Genre]);
		local nDetail = tonumber(tbData[tbStuffHeader.DetailType]);
		local nParticular = tonumber(tbData[tbStuffHeader.ParticularType]);
		local nLevel = tonumber(tbData[tbStuffHeader.Level]);
		local nPrice = tonumber(tbData[tbStuffHeader.Price]);
		if (nGenre and nDetail and nParticular and nLevel and nPrice and nPrice > 0) then
			tbPrices[self:CraftTemplateKey(nGenre, nDetail, nParticular, nLevel)] = nPrice;
		end
	end

	local tbGoods = {};
	for nRow = 2, #tbGoodsFile do
		local tbData = tbGoodsFile[nRow];
		local nGoodsId = tonumber(tbData[tbGoodsHeader.Id]);
		local nGenre = tonumber(tbData[tbGoodsHeader.Genre]);
		local nDetail = tonumber(tbData[tbGoodsHeader.DetailType]);
		local nParticular = tonumber(tbData[tbGoodsHeader.ParticularType]);
		local nLevel = tonumber(tbData[tbGoodsHeader.Level]);
		if (nGoodsId and nGenre and nDetail and nParticular and nLevel) then
			local szTemplate = self:CraftTemplateKey(nGenre, nDetail, nParticular, nLevel);
			local nPrice = tbPrices[szTemplate];
			if (nPrice and nPrice > 0) then
				tbGoods[nGoodsId] = { nPrice = nPrice, szTemplate = szTemplate };
			end
		end
	end

	local tbCatalog = {};
	local tbTemplateOwner = {};
	local nLoaded = 0;
	for nRow = 2, #tbBuySellFile do
		local tbData = tbBuySellFile[nRow];
		local nShopId = tonumber(tbData[tbBuySellHeader.ShopId]);
		if (nShopId and nShopId >= 16 and nShopId <= 20) then
			local tbShop = {};
			for nPosition = 1, 150 do
				local nColumn = tbBuySellHeader["Item"..nPosition];
				local nGoodsId = nColumn and tonumber(tbData[nColumn]);
				if (not nGoodsId or nGoodsId <= 0) then
					break
				end
				local tbGoodsData = tbGoods[nGoodsId];
				if (not tbGoodsData) then
					self.szCraftCatalogError = "craft_shop_goods_unpriced";
					return 0;
				end
				local szOwner = tbTemplateOwner[tbGoodsData.szTemplate];
				local szCurrent = nShopId..":"..nPosition;
				if (szOwner and szOwner ~= szCurrent) then
					self.szCraftCatalogError = "craft_shop_template_duplicate";
					return 0;
				end
				tbTemplateOwner[tbGoodsData.szTemplate] = szCurrent;
				tbShop[nGoodsId] = tbGoodsData;
				nLoaded = nLoaded + 1;
			end
			tbCatalog[nShopId] = tbShop;
		end
	end
	if (nLoaded <= 0) then
		self.szCraftCatalogError = "craft_catalog_empty";
		return 0;
	end
	self.tbCraftShopGoods = tbCatalog;
	self.szCraftCatalogError = nil;
	self.nCraftCatalogLoaded = 1;
	return 1;
end

function tb:LoadOnline()
	self.tbOnline = {};
	local tbFile = KLib.LoadTabFile(self.szOnlineFile);
	if (not tbFile) then
		return 0;
	end
	for nRow = 2, #tbFile do
		local szName = tbFile[nRow][1];
		local nSeen = tonumber(tbFile[nRow][2]);
		local szSessionToken = tbFile[nRow][3];
		if (szName and szName ~= "" and nSeen and self:IsValidSessionToken(szSessionToken)) then
			self.tbOnline[szName] = { nSeen = nSeen, szSessionToken = szSessionToken };
		end
	end
	return 1;
end

function tb:IsAlive(szName, nNow, szSessionToken)
	local tbHeartbeat = self.tbOnline[szName];
	if (not tbHeartbeat or tbHeartbeat.szSessionToken ~= szSessionToken or
		nNow - tbHeartbeat.nSeen > self.nHeartbeatMax or
		tbHeartbeat.nSeen - nNow > self.nHeartbeatFutureSkew) then
		return 0;
	end
	return 1;
end

function tb:LoadProcessed(nNow)
	local tbFile = KLib.LoadTabFile(self.szDoneFile);
	if (not tbFile) then
		return 0;
	end
	local tbProcessed = {};
	local nMinimum = (nNow or GetTime()) - self.nLedgerRetention;
	for szRequestId, nSeenAt in pairs(self.tbProcessed or {}) do
		nSeenAt = tonumber(nSeenAt) or 0;
		if (nSeenAt == 1 or nSeenAt >= nMinimum) then
			tbProcessed[szRequestId] = nSeenAt;
		end
	end
	for nRow = 2, #tbFile do
		local szRequestId = tbFile[nRow][1];
		local nDoneAt = tonumber(tbFile[nRow][6]) or 0;
		if (szRequestId and szRequestId ~= "" and (nDoneAt == 0 or nDoneAt >= nMinimum)) then
			tbProcessed[szRequestId] = nDoneAt > 0 and nDoneAt or (nNow or GetTime());
		end
	end
	self.tbProcessed = tbProcessed;
	return 1;
end

function tb:DailyMemberKey(szDay, nTeam, szRole)
	return szDay.."|"..nTeam.."|"..szRole;
end

function tb:DailyTeamKey(szDay, nTeam)
	return szDay.."|"..nTeam;
end

function tb:LoadDaily()
	local szToday = GetLocalDate("%Y%m%d");
	local tbFile = KLib.LoadTabFile(self.szDailyFile);
	if (not tbFile) then
		return 0;
	end
	local tbDailyBase = {};
	local tbDailyMemberDone = {};
	local tbDailyTeamDone = {};
	local szPrefix = szToday.."|";
	for szKey, tbBase in pairs(self.tbDailyBase or {}) do
		if (string.sub(szKey, 1, string.len(szPrefix)) == szPrefix) then
			tbDailyBase[szKey] = tbBase;
		end
	end
	for szKey, bDone in pairs(self.tbDailyMemberDone or {}) do
		if (string.sub(szKey, 1, string.len(szPrefix)) == szPrefix) then
			tbDailyMemberDone[szKey] = bDone;
		end
	end
	for szKey, bDone in pairs(self.tbDailyTeamDone or {}) do
		if (string.sub(szKey, 1, string.len(szPrefix)) == szPrefix) then
			tbDailyTeamDone[szKey] = bDone;
		end
	end
	for nRow = 2, #tbFile do
		local szKind = tbFile[nRow][1];
		local szDay = tbFile[nRow][2];
		local nTeam = tonumber(tbFile[nRow][3]);
		local szRole = tbFile[nRow][4] or "";
		if (szDay == szToday and szKind == "BASE" and nTeam and szRole ~= "") then
			local szKey = self:DailyMemberKey(szDay, nTeam, szRole);
			tbDailyBase[szKey] = {
				nGTP = tonumber(tbFile[nRow][7]),
				nMKP = tonumber(tbFile[nRow][8]),
			};
		elseif (szDay == szToday and szKind == "MEMBER_DONE" and nTeam and szRole ~= "") then
			tbDailyMemberDone[self:DailyMemberKey(szDay, nTeam, szRole)] = 1;
		elseif (szDay == szToday and szKind == "TEAM_DONE" and nTeam) then
			tbDailyTeamDone[self:DailyTeamKey(szDay, nTeam)] = 1;
		end
	end
	self.tbDailyBase = tbDailyBase;
	self.tbDailyMemberDone = tbDailyMemberDone;
	self.tbDailyTeamDone = tbDailyTeamDone;
	return 1;
end

function tb:LoadEffects(nNow)
	local tbFile = KLib.LoadTabFile(self.szEffectFile);
	if (not tbFile) then
		return 0;
	end
	local tbLatest = {};
	local nMinimum = (nNow or GetTime()) - self.nLedgerRetention;
	for nRow = 2, #tbFile do
		local szRequestId = tbFile[nRow][1];
		if (szRequestId and szRequestId ~= "") then
			local bPhased = #tbFile[nRow] >= 10;
			local nCreatedAt = tonumber(tbFile[nRow][bPhased and 10 or 9]) or 0;
			tbLatest[szRequestId] = {
				szRole = tbFile[nRow][2] or "",
				szOperation = tbFile[nRow][3] or "",
				szSignature = tbFile[nRow][4] or "",
				nBeforeA = tonumber(tbFile[nRow][5]) or 0,
				nTargetA = tonumber(tbFile[nRow][6]) or 0,
				nBeforeB = tonumber(tbFile[nRow][7]) or 0,
				nTargetB = tonumber(tbFile[nRow][8]) or 0,
				nPhase = bPhased and (tonumber(tbFile[nRow][9]) or 0) or 0,
				nCreatedAt = nCreatedAt > 0 and nCreatedAt or (nNow or GetTime()),
			};
		end
	end
	for szRequestId, tbEffect in pairs(self.tbEffects or {}) do
		local tbLoaded = tbLatest[szRequestId];
		local nMemoryTime = tonumber(tbEffect.nCreatedAt) or 0;
		local nLoadedTime = tbLoaded and (tonumber(tbLoaded.nCreatedAt) or 0) or 0;
		local nMemoryPhase = tonumber(tbEffect.nPhase) or 0;
		local nLoadedPhase = tbLoaded and (tonumber(tbLoaded.nPhase) or 0) or 0;
		if (not tbLoaded or nMemoryTime > nLoadedTime or
			(nMemoryTime == nLoadedTime and nMemoryPhase > nLoadedPhase)) then
			tbLatest[szRequestId] = tbEffect;
		end
	end
	local tbEffects = {};
	local tbPendingEffects = {};
	for szRequestId, tbEffect in pairs(tbLatest) do
		local nCreatedAt = tonumber(tbEffect.nCreatedAt) or 0;
		local nPhase = tonumber(tbEffect.nPhase) or self.EFFECT_PHASE_AUTHORIZED;
		local bResumable = tbEffect.szOperation == "CRYSTAL_EXCHANGE" or
			tbEffect.szOperation == "ENHANCE_TRANSFER_DIRECT";
		local bPending = bResumable and nPhase >= self.EFFECT_PHASE_MUTATION_INTENT and
			nPhase < self.EFFECT_PHASE_DONE;
		if (tbEffect.szOperation == "REPAIR_KIMTE" and (tonumber(tbEffect.nTargetB) or 0) < 0) then
			bPending = true;
		end
		if (bPending or nCreatedAt == 0 or nCreatedAt >= nMinimum) then
			tbEffects[szRequestId] = tbEffect;
			if (bResumable and nPhase >= self.EFFECT_PHASE_MUTATION_INTENT and
				(nPhase < self.EFFECT_PHASE_DONE or not self.tbProcessed[szRequestId])) then
				tbPendingEffects[szRequestId] = tbEffect;
			end
		end
	end
	self.tbEffects = tbEffects;
	self.tbPendingEffects = tbPendingEffects;
	return 1;
end

function tb:AppendFileWithHeader(szPath, szHeader, szLine)
	local szCurrent = KFile.ReadTxtFile(szPath);
	if (not szCurrent or szCurrent == "") then
		if (KFile.WriteFile(szPath, szHeader) ~= 1) then
			return 0;
		end
	end
	return KFile.AppendFile(szPath, szLine);
end

function tb:AppendDone(szRequestId, szRole, szOperation, szStatus, szDetail)
	local szHeader = "RequestId\tRoleName\tOperation\tStatus\tDetail\tUnixTime\n";
	local szLine = string.format("%s\t%s\t%s\t%s\t%s\t%d\n",
		szRequestId, szRole, szOperation, szStatus, szDetail or "", GetTime());
	return self:AppendFileWithHeader(self.szDoneFile, szHeader, szLine);
end

function tb:AppendDaily(szKind, szDay, nTeam, szRole, nBeforeGTP, nBeforeMKP, nTargetGTP, nTargetMKP)
	local szHeader = "Kind\tDay\tTeam\tRoleName\tBeforeGTP\tBeforeMKP\tTargetGTP\tTargetMKP\n";
	local szLine = string.format("%s\t%s\t%d\t%s\t%d\t%d\t%d\t%d\n",
		szKind, szDay, nTeam, szRole or "", nBeforeGTP or 0, nBeforeMKP or 0,
		nTargetGTP or 0, nTargetMKP or 0);
	return self:AppendFileWithHeader(self.szDailyFile, szHeader, szLine);
end

function tb:AppendEffect(szRequestId, szRole, szOperation, szSignature,
	nBeforeA, nTargetA, nBeforeB, nTargetB, nPhase)
	local szHeader = "RequestId\tRoleName\tOperation\tSignature\tBeforeA\tTargetA\tBeforeB\tTargetB\tPhase\tUnixTime\n";
	local szLine = string.format("%s\t%s\t%s\t%s\t%.0f\t%.0f\t%.0f\t%.0f\t%.0f\t%.0f\n",
		szRequestId, szRole, szOperation, szSignature, nBeforeA or 0, nTargetA or 0,
		nBeforeB or 0, nTargetB or 0, nPhase or 0, GetTime());
	return self:AppendFileWithHeader(self.szEffectFile, szHeader, szLine);
end

function tb:EnsureEffect(szRequestId, szRole, szOperation, szSignature,
	nBeforeA, nTargetA, nBeforeB, nTargetB)
	local tbEffect = self.tbEffects[szRequestId];
	if (tbEffect) then
		if (tbEffect.szRole ~= szRole or tbEffect.szOperation ~= szOperation or
			tbEffect.szSignature ~= szSignature) then
			return nil, "effect_signature_mismatch";
		end
		return tbEffect;
	end
	if (self:AppendEffect(szRequestId, szRole, szOperation, szSignature,
		nBeforeA, nTargetA, nBeforeB, nTargetB, self.EFFECT_PHASE_AUTHORIZED) ~= 1) then
		return nil, "effect_ledger_write_failed";
	end
	tbEffect = {
		szRole = szRole,
		szOperation = szOperation,
		szSignature = szSignature,
		nBeforeA = nBeforeA or 0,
		nTargetA = nTargetA or 0,
		nBeforeB = nBeforeB or 0,
		nTargetB = nTargetB or 0,
		nPhase = self.EFFECT_PHASE_AUTHORIZED,
		nCreatedAt = GetTime(),
	};
	self.tbEffects[szRequestId] = tbEffect;
	return tbEffect;
end

function tb:UpdateEffectPhase(szRequestId, tbEffect, nPhase)
	if (not tbEffect or nPhase < (tonumber(tbEffect.nPhase) or 0)) then
		return 0;
	end
	if (self:AppendEffect(szRequestId, tbEffect.szRole, tbEffect.szOperation,
		tbEffect.szSignature, tbEffect.nBeforeA, tbEffect.nTargetA,
		tbEffect.nBeforeB, tbEffect.nTargetB, nPhase) ~= 1) then
		return 0;
	end
	tbEffect.nPhase = nPhase;
	tbEffect.nCreatedAt = GetTime();
	self.tbEffects[szRequestId] = tbEffect;
	if ((tbEffect.szOperation == "CRYSTAL_EXCHANGE" or
		tbEffect.szOperation == "ENHANCE_TRANSFER_DIRECT") and
		nPhase >= self.EFFECT_PHASE_MUTATION_INTENT) then
		self.tbPendingEffects[szRequestId] = tbEffect;
	end
	return 1;
end

function tb:Finish(szRequestId, szRole, szOperation, szStatus, szDetail)
	if (self:AppendDone(szRequestId, szRole, szOperation, szStatus, szDetail) ~= 1) then
		print(string.format("[BotOperations] receipt_write_failed request=%s role=%s op=%s",
			szRequestId, szRole, szOperation));
		return 0;
	end
	self.tbProcessed[szRequestId] = GetTime();
	self.tbPendingEffects[szRequestId] = nil;
	if (self.tbRoleInFlight[szRole] == szRequestId) then
		self.tbRoleInFlight[szRole] = nil;
	end
	print(string.format("[BotOperations] %s role=%s op=%s status=%s detail=%s",
		szRequestId, szRole, szOperation, szStatus, szDetail or ""));
	return 1;
end

function tb:BuildPendingEffectRow(szRequestId, tbEffect, nNow)
	if (tbEffect.szOperation == "ENHANCE_TRANSFER_DIRECT") then
		local tbMeta = self:ParseTransferSignature(tbEffect.szSignature);
		if (not tbMeta) then
			return nil;
		end
		return { "v1", szRequestId, tbEffect.szRole, tbEffect.szOperation,
			tbMeta.nOldId, tbMeta.nNewId, tbMeta.nExpectedEnhance, nNow };
	elseif (tbEffect.szOperation == "CRYSTAL_EXCHANGE") then
		local nFrom, nTo, nBind, nBatches, nSourceId = string.match(tbEffect.szSignature or "",
			"^exchange:(%d+):(%d+):(%d+):(%d+):(%d+)$");
		if (not nFrom) then
			nFrom, nTo, nBind, nBatches = string.match(tbEffect.szSignature or "",
				"^exchange:(%d+):(%d+):(%d+):(%d+)$");
			nSourceId = 0;
		end
		if (not nFrom) then
			return nil;
		end
		return { "v1", szRequestId, tbEffect.szRole, tbEffect.szOperation,
			tonumber(nFrom), tonumber(nTo), tonumber(nBind), tonumber(nBatches),
			tonumber(nSourceId) or 0, nNow };
	end
	return nil;
end

function tb:ProcessPendingEffects(nNow)
	local tbRequestIds = {};
	for szRequestId in pairs(self.tbPendingEffects or {}) do
		tbRequestIds[#tbRequestIds + 1] = szRequestId;
	end
	local nHandled = 0;
	local nWork = 0;
	for _, szRequestId in ipairs(tbRequestIds) do
		local tbEffect = self.tbPendingEffects[szRequestId];
		local tbRow = tbEffect and self:BuildPendingEffectRow(szRequestId, tbEffect, nNow);
		if (tbRow) then
			local bAttempted, nRowWork = self:ProcessRowProtected(tbRow, nNow);
			if (bAttempted == 1) then
				nHandled = nHandled + 1;
				nWork = nWork + math.max(1, tonumber(nRowWork) or 1);
				if (nHandled >= self.nMaxPerPoll or nWork >= self.nMaxWorkPerPoll) then
					break
				end
			end
		end
	end
	return nHandled, nWork;
end

function tb:OnTimer()
	local nGlobalDepth = Setting.tbGolbalObjStack and #Setting.tbGolbalObjStack or 0;
	local bCall, nResult = Lib:CallBack({ self.OnTimerUnsafe, self });
	if (bCall) then
		return nResult or 1;
	end
	while (Setting.tbGolbalObjStack and #Setting.tbGolbalObjStack > nGlobalDepth) do
		Setting:RestoreGlobalObj();
	end
	print(string.format("[BotOperations] timer_runtime_error error=%s", tostring(nResult or "unknown")));
	return 1;
end

function tb:OnTimerUnsafe()
	local nNow = GetTime();
	if (nNow - self.nRosterLoaded >= self.nRosterReload) then
		self:LoadRoster();
		self:LoadPolicy();
	end
	self:LoadOnline();
	if (nNow - self.nLedgerLoaded >= self.nLedgerReload) then
		self:LoadProcessed(nNow);
		self:LoadDaily();
		self:LoadEffects(nNow);
		self.nLedgerLoaded = nNow;
	end

	local nHandled, nWork = self:ProcessPendingEffects(nNow);
	if (nHandled >= self.nMaxPerPoll or nWork >= self.nMaxWorkPerPoll) then
		return 1;
	end
	local tbFile = KLib.LoadTabFile(self.szRequestFile);
	if (not tbFile) then
		return 1;
	end
	for nRow = 1, #tbFile do
		local bAttempted, nRowWork = self:ProcessRowProtected(tbFile[nRow], nNow);
		if (bAttempted == 1) then
			nHandled = nHandled + 1;
			nWork = nWork + math.max(1, tonumber(nRowWork) or 1);
			if (nHandled >= self.nMaxPerPoll or nWork >= self.nMaxWorkPerPoll) then
				break
			end
		end
	end
	return 1;
end

function tb:ProcessRowProtected(tbRow, nNow)
	local szRequestId = tbRow and tbRow[2];
	if (szRequestId and self.tbRuntimeFailed[szRequestId]) then
		return 0;
	end
	local nGlobalDepth = Setting.tbGolbalObjStack and #Setting.tbGolbalObjStack or 0;
	local bCall, bAttempted, nRowWork = Lib:CallBack({ self.ProcessRow, self, tbRow, nNow });
	if (bCall) then
		return bAttempted, nRowWork;
	end
	while (Setting.tbGolbalObjStack and #Setting.tbGolbalObjStack > nGlobalDepth) do
		Setting:RestoreGlobalObj();
	end
	local szRole = tbRow and tbRow[3] or "";
	local szOperation = tbRow and tbRow[4] or "";
	print(string.format("[BotOperations] runtime_error request=%s role=%s op=%s error=%s",
		tostring(szRequestId or ""), tostring(szRole), tostring(szOperation), tostring(bAttempted or "unknown")));
	if (szRequestId and szRequestId ~= "" and szRole ~= "" and szOperation ~= "" and
		not self.tbProcessed[szRequestId] and not self.tbEffects[szRequestId]) then
		self:Finish(szRequestId, szRole, szOperation, "REJECTED", "runtime_error");
	else
		self.tbRuntimeFailed[szRequestId or ""] = 1;
	end
	return 1, 1;
end

function tb:ProcessRow(tbRow, nNow)
	if (not tbRow or #tbRow < 6 or (tbRow[1] ~= "v1" and tbRow[1] ~= "v2")) then
		return 0;
	end
	local szVersion = tbRow[1];
	local szRequestId = tbRow[2];
	local szRole = tbRow[3];
	local szOperation = tbRow[4];
	local nIssuedAt = tonumber(tbRow[#tbRow]);
	if (not szRequestId or szRequestId == "" or self.tbProcessed[szRequestId]) then
		return 0;
	end
	if (not szRole or szRole == "" or not szOperation or not nIssuedAt) then
		return 0;
	end
	local tbExistingEffect = self.tbEffects[szRequestId];
	if (tbExistingEffect and (tbExistingEffect.szRole ~= szRole or
		tbExistingEffect.szOperation ~= szOperation)) then
		return 0;
	end
	local nExistingPhase = tbExistingEffect and
		(tonumber(tbExistingEffect.nPhase) or self.EFFECT_PHASE_AUTHORIZED) or 0;
	local bAuthorizedResume = tbExistingEffect and
		(szOperation == "CRYSTAL_EXCHANGE" or szOperation == "ENHANCE_TRANSFER_DIRECT") and
		nExistingPhase >= self.EFFECT_PHASE_MUTATION_INTENT and 1 or 0;
	if ((nNow - nIssuedAt > self.nMaxAgeSeconds or nIssuedAt - nNow > self.nMaxAgeSeconds) and
		not tbExistingEffect) then
		self:Finish(szRequestId, szRole, szOperation, "REJECTED", "expired");
		return 1, 1;
	end
	local tbOperationRow = tbRow;
	local szSessionToken;
	if (szVersion == "v2") then
		if (#tbRow >= 7 and self:IsValidSessionToken(tbRow[5])) then
			szSessionToken = tbRow[5];
			tbOperationRow = { "v1", szRequestId, szRole, szOperation };
			for nIndex = 6, #tbRow do
				tbOperationRow[#tbOperationRow + 1] = tbRow[nIndex];
			end
		elseif (bAuthorizedResume == 1) then
			return 0;
		end
	end
	if (bAuthorizedResume ~= 1) then
		if (szVersion ~= "v2" or not szSessionToken) then
			self:Finish(szRequestId, szRole, szOperation, "REJECTED", "bot_session_required");
			return 1, 1;
		end
		local tbRosterRole = self.tbRoster[szRole];
		if (not tbRosterRole or tbRosterRole.szSessionToken ~= szSessionToken) then
			self:LoadRoster();
			tbRosterRole = self.tbRoster[szRole];
		end
		if (not tbRosterRole) then
			self:Finish(szRequestId, szRole, szOperation, "REJECTED", "role_not_in_roster");
			return 1, 1;
		end
		if (tbRosterRole.szSessionToken ~= szSessionToken) then
			self:Finish(szRequestId, szRole, szOperation, "REJECTED", "bot_session_mismatch");
			return 1, 1;
		end
		if (self:IsAlive(szRole, nNow, szSessionToken) ~= 1) then
			self:LoadOnline();
			if (self:IsAlive(szRole, nNow, szSessionToken) ~= 1) then
				return 0;
			end
		end
	end

	local nPlayerId = KGCPlayer.GetPlayerIdByName(szRole);
	if (not nPlayerId) then
		return 0;
	end
	local pPlayer = KPlayer.GetPlayerObjById(nPlayerId);
	if (not pPlayer) then
		return 0;
	end
	if (szOperation == "ENHANCE_TRANSFER_DIRECT") then
		local szActiveRequest = self.tbRoleInFlight[szRole];
		if (szActiveRequest and szActiveRequest ~= szRequestId) then
			return 0;
		end
		self.tbRoleInFlight[szRole] = szRequestId;
	end

	local bOK, szDetail, nWork, bRetry;
	if (szOperation == "LIFESKILL_LEVEL") then
		bOK, szDetail = self:ProcessLifeSkill(pPlayer, tbOperationRow);
	elseif (szOperation == "PARTY_DAILY_RESOURCE") then
		bOK, szDetail, nWork = self:ProcessDailyResource(pPlayer, tbOperationRow, nNow);
	elseif (szOperation == "CRAFT_GOODS_CASH") then
		bOK, szDetail = self:ProcessCraftGoodsCash(pPlayer, tbOperationRow);
	elseif (szOperation == "REPAIR_KIMTE") then
		bOK, szDetail, nWork, bRetry = self:ProcessKimTe(pPlayer, tbOperationRow, szRequestId);
	elseif (szOperation == "CRYSTAL_EXCHANGE") then
		bOK, szDetail, nWork, bRetry = self:ProcessCrystalExchange(pPlayer, tbOperationRow, szRequestId);
	elseif (szOperation == "ENHANCE_TRANSFER_DIRECT") then
		bOK, szDetail, nWork, bRetry = self:ProcessEnhanceTransferDirect(pPlayer, tbOperationRow, szRequestId);
	else
		self:Finish(szRequestId, szRole, szOperation, "REJECTED", "operation_not_allowed");
		return 1, 1;
	end
	if (bRetry == 1) then
		print(string.format("[BotOperations] retry_pending request=%s role=%s op=%s detail=%s",
			szRequestId, szRole, szOperation, szDetail or ""));
		return 1, nWork or 1;
	end
	self:Finish(szRequestId, szRole, szOperation, bOK == 1 and "OK" or "REJECTED", szDetail);
	return 1, nWork or 1;
end

function tb:ProcessLifeSkill(pPlayer, tbRow)
	local nRecipeId = tonumber(tbRow[5]);
	if (not nRecipeId or nRecipeId < 1 or nRecipeId > 65535 or
		nRecipeId ~= math.floor(nRecipeId)) then
		return 0, "invalid_lifeskill_recipe_request";
	end
	local tbRecipe = LifeSkill.tbRecipeDatas and LifeSkill.tbRecipeDatas[nRecipeId];
	if (not tbRecipe) then
		return 0, "lifeskill_recipe_not_loaded";
	end
	local nSkillId = tonumber(tbRecipe.Belong);
	local nTarget = tonumber(tbRecipe.SkillLevel);
	local tbSkillData = nSkillId and LifeSkill.tbLifeSkillDatas and
		LifeSkill.tbLifeSkillDatas[nSkillId];
	if (not nSkillId or nSkillId < 1 or nSkillId ~= math.floor(nSkillId) or
		not nTarget or nTarget < 1 or nTarget ~= math.floor(nTarget) or
		not tbSkillData or nTarget > (tonumber(tbSkillData.MaxLevel) or 0)) then
		return 0, "lifeskill_recipe_data_invalid";
	end
	local nBefore = LifeSkill:GetSkillLevel(pPlayer, nSkillId);
	if (nBefore <= 0) then
		LifeSkill:AddLifeSkill(pPlayer, nSkillId, nTarget);
	elseif (nBefore < nTarget) then
		LifeSkill:SetSkillLevel(pPlayer, nSkillId, nTarget);
	end
	local nAfter = LifeSkill:GetSkillLevel(pPlayer, nSkillId);
	if (nAfter < nTarget) then
		return 0, string.format("lifeskill_not_applied:%d:%d", nBefore, nAfter);
	end
	return 1, string.format("recipe=%d skill=%d before=%d target=%d after=%d",
		nRecipeId, nSkillId, nBefore, nTarget, nAfter);
end

function tb:ConfiguredTeamSize(nTeam)
	local nCount = 0;
	for _, tbRole in pairs(self.tbRoster) do
		if (tbRole.nTeam == nTeam) then
			nCount = nCount + 1;
		end
	end
	return nCount;
end

function tb:ProcessDailyResource(pPlayer, tbRow, nNow)
	local nTeam = tonumber(tbRow[5]);
	local tbLeader = self.tbRoster[pPlayer.szName];
	if (not nTeam or not tbLeader or tbLeader.nTeam ~= nTeam or tbLeader.nPosition ~= 1) then
		return 0, "configured_leader_mismatch";
	end
	if (pPlayer.nTeamId <= 0 or pPlayer.IsCaptain() ~= 1) then
		return 0, "not_current_party_captain";
	end
	-- Do not rely on the periodic reload when a reconnect sends a request near
	-- another GameServer's completed write.
	self:LoadDaily();
	local szDay = GetLocalDate("%Y%m%d");
	local szTeamKey = self:DailyTeamKey(szDay, nTeam);
	if (self.tbDailyTeamDone[szTeamKey]) then
		return 1, "already_granted_today";
	end

	local tbMemberIds, nMemberCount = KTeam.GetTeamMemberList(pPlayer.nTeamId);
	if (not tbMemberIds) then
		return 0, "party_not_found";
	end
	nMemberCount = nMemberCount or #tbMemberIds;
	local nConfigured = self:ConfiguredTeamSize(nTeam);
	if (nConfigured < 1 or nMemberCount ~= nConfigured or nMemberCount > 6) then
		return 0, string.format("party_size_mismatch:%d:%d", nMemberCount, nConfigured);
	end

	local tbMembers = {};
	for _, nMemberId in ipairs(tbMemberIds) do
		local pMember = KPlayer.GetPlayerObjById(nMemberId);
		if (not pMember) then
			return 0, "party_member_not_on_this_gameserver";
		end
		local tbConfigured = self.tbRoster[pMember.szName];
		if (not tbConfigured or tbConfigured.nTeam ~= nTeam) then
			return 0, "party_contains_non_roster_member";
		end
		if (self:IsAlive(pMember.szName, nNow, tbConfigured.szSessionToken) ~= 1) then
			return 0, "party_member_bot_offline";
		end
		tbMembers[#tbMembers + 1] = pMember;
	end

	for _, pMember in ipairs(tbMembers) do
		local szMemberKey = self:DailyMemberKey(szDay, nTeam, pMember.szName);
		if (not self.tbDailyMemberDone[szMemberKey]) then
			local tbBase = self.tbDailyBase[szMemberKey];
			local bNewBase = 0;
			if (not tbBase) then
				tbBase = {
					nGTP = pMember.dwCurGTP + self.nDailyAmount,
					nMKP = pMember.dwCurMKP + self.nDailyAmount,
				};
				if (self:AppendDaily("BASE", szDay, nTeam, pMember.szName,
					pMember.dwCurGTP, pMember.dwCurMKP, tbBase.nGTP, tbBase.nMKP) ~= 1) then
					return 0, "daily_ledger_write_failed";
				end
				self.tbDailyBase[szMemberKey] = tbBase;
				bNewBase = 1;
			elseif (pMember.dwCurGTP < tbBase.nGTP or pMember.dwCurMKP < tbBase.nMKP) then
				-- The previous attempt may have granted resources and then lost its
				-- receipt. Topping up here could grant more than 22,500 after the
				-- member spends points, so leave the ambiguous state untouched.
				return 0, "daily_member_state_ambiguous";
			end
			if (bNewBase == 1) then
				pMember.ChangeCurGatherPoint(self.nDailyAmount);
				pMember.ChangeCurMakePoint(self.nDailyAmount);
			end
			if (pMember.dwCurGTP < tbBase.nGTP or pMember.dwCurMKP < tbBase.nMKP) then
				return 0, "daily_resource_not_applied";
			end
			if (self:AppendDaily("MEMBER_DONE", szDay, nTeam, pMember.szName, 0, 0,
				tbBase.nGTP, tbBase.nMKP) ~= 1) then
				return 0, "daily_member_receipt_failed";
			end
			self.tbDailyMemberDone[szMemberKey] = 1;
		end
	end

	if (self:AppendDaily("TEAM_DONE", szDay, nTeam, "", 0, 0, 0, 0) ~= 1) then
		return 0, "daily_team_receipt_failed";
	end
	self.tbDailyTeamDone[szTeamKey] = 1;
	return 1, string.format("team=%d members=%d gtp=%d mkp=%d", nTeam, nMemberCount,
		self.nDailyAmount, self.nDailyAmount), nMemberCount;
end

function tb:ProcessCraftGoodsCash(pPlayer, tbRow)
	local nShopId = tonumber(tbRow[5]);
	local nGoodsId = tonumber(tbRow[6]);
	local nCount = tonumber(tbRow[7]);
	if (not nShopId or nShopId < 16 or nShopId > 20 or
		nShopId ~= math.floor(nShopId) or not nGoodsId or nGoodsId < 1 or
		nGoodsId > 2147483647 or nGoodsId ~= math.floor(nGoodsId) or
		not nCount or nCount < 1 or nCount > self.nMaxItemCount or
		nCount ~= math.floor(nCount)) then
		return 0, "invalid_craft_goods_cash_request";
	end
	if (self.nCraftCatalogLoaded ~= 1 or not self.tbCraftShopGoods) then
		return 0, self.szCraftCatalogError or "craft_catalog_unavailable";
	end
	local tbShop = self.tbCraftShopGoods[nShopId];
	local tbGoods = tbShop and tbShop[nGoodsId];
	local nUnitPrice = tbGoods and tonumber(tbGoods.nPrice);
	if (not nUnitPrice or nUnitPrice <= 0 or nUnitPrice ~= math.floor(nUnitPrice)) then
		return 0, "craft_goods_not_in_verified_shop";
	end
	local nTarget = nUnitPrice * nCount;
	if (nTarget < 1 or nTarget > self.nMaxMoneyTarget or
		nTarget > pPlayer.GetMaxCarryMoney()) then
		return 0, "craft_goods_cash_target_too_large";
	end
	local nBefore = pPlayer.nCashMoney;
	local nDelta = nTarget - nBefore;
	if (nDelta > 0) then
		pPlayer.Earn(nDelta, self.nEarnReason);
	end
	if (pPlayer.nCashMoney < nTarget) then
		return 0, "craft_goods_cash_not_applied";
	end
	return 1, string.format(
		"shop=%d goods=%d template=%s count=%d unit=%d before=%d target=%d delta=%d after=%d",
		nShopId, nGoodsId, tbGoods.szTemplate, nCount, nUnitPrice, nBefore, nTarget,
		math.max(0, nDelta), pPlayer.nCashMoney);
end

function tb:CanAdd(pPlayer, nGenre, nDetail, nParticular, nLevel, nBind, nCount)
	local tbItem = {
		nGenre = nGenre, nDetail = nDetail, nParticular = nParticular, nLevel = nLevel,
		nSeries = -1, bBind = nBind, nCount = nCount,
	};
	return pPlayer.CanAddItemIntoBag(tbItem);
end

-- An authorized exchange owns the exact output target. Partial additions are
-- retained and resumed instead of rolled back, avoiding a second crash window.
function tb:AddItemsToTargetResumable(pPlayer, nGenre, nDetail, nParticular, nLevel,
	nCountBind, nAddBind, nTarget)
	local nCurrent = pPlayer.GetItemCountInBags(nGenre, nDetail, nParticular, nLevel, -1, nCountBind);
	local nNeed = nTarget - nCurrent;
	if (nNeed <= 0) then
		return 1, 0;
	end
	if (self:CanAdd(pPlayer, nGenre, nDetail, nParticular, nLevel, nAddBind, nNeed) ~= 1 or
		pPlayer.CountFreeBagCell() < nNeed) then
		return 0, 0, "item_target_bag_full";
	end
	local nCreated = 0;
	for nIndex = 1, nNeed do
		-- AddItemEx forwards bForceBind into KItem.AddPlayerItem, so binding is
		-- part of the native create operation and survives effect resumption.
		local pItem = pPlayer.AddItemEx(nGenre, nDetail, nParticular, nLevel,
			{ bForceBind = nAddBind, bMsg = 0 });
		if (not pItem) then
			return 0, nCreated, "item_add_pending";
		end
		nCreated = nCreated + 1;
	end
	local nAfter = pPlayer.GetItemCountInBags(
		nGenre, nDetail, nParticular, nLevel, -1, nCountBind);
	local nAdded = math.max(0, nAfter - nCurrent);
	if (nAfter ~= nTarget) then
		return 0, nAdded, "item_add_pending";
	end
	return 1, nAdded;
end

function tb:PlayerItemRooms()
	local tbRooms = { Item.ROOM_EQUIP };
	for _, nRoom in ipairs(Item.BAG_ROOM or {}) do
		tbRooms[#tbRooms + 1] = nRoom;
	end
	return tbRooms;
end

function tb:IsBagRoom(nRoom)
	for _, nBagRoom in ipairs(Item.BAG_ROOM or {}) do
		if (nRoom == nBagRoom) then
			return 1;
		end
	end
	return 0;
end

function tb:FindPlayerEquipmentById(pPlayer, nEquipmentId)
	for _, nRoom in ipairs(self:PlayerItemRooms()) do
		local tbIndexes = pPlayer.FindAllItem(nRoom) or {};
		for _, nIndex in ipairs(tbIndexes) do
			local pItem = KItem.GetItemObj(nIndex);
			if (pItem and pItem.dwId == nEquipmentId and pItem.IsEquip() == 1) then
				return pItem, nRoom;
			end
		end
	end
	return nil;
end

function tb:FindPlayerBagItemById(pPlayer, nItemId)
	for _, nRoom in ipairs(Item.BAG_ROOM or {}) do
		local tbIndexes = pPlayer.FindAllItem(nRoom) or {};
		for _, nIndex in ipairs(tbIndexes) do
			local pItem = KItem.GetItemObj(nIndex);
			if (pItem and pItem.dwId == nItemId) then
				return pItem, nRoom;
			end
		end
	end
	return nil;
end

function tb:BuildTransferSignature(nOldId, nNewId, nExpectedEnhance, tbContext, pOld, pNew)
	return string.format(
		"transfer:%.0f:%.0f:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d:%d",
		nOldId, nNewId, nExpectedEnhance, tbContext.nNewEnhanceBefore,
		tbContext.tbPolicy.nTask, tbContext.nQuotaBefore, tbContext.nForceBind,
		tbContext.bHighTransfer, pOld.nGenre, pOld.nDetail, pOld.nParticular,
		pOld.nLevel, (tonumber(pOld.nSeries) or -1) + 1, tonumber(pOld.nRefineLevel) or 0,
		pOld.IsBind(), pNew.nGenre, pNew.nDetail, pNew.nParticular, pNew.nLevel,
		(tonumber(pNew.nSeries) or -1) + 1, tonumber(pNew.nRefineLevel) or 0, pNew.IsBind());
end

function tb:ParseTransferSignature(szSignature)
	local tbValues = { string.match(szSignature or "",
		"^transfer:(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+):(%d+)$") };
	if (#tbValues ~= 22) then
		return nil;
	end
	for nIndex = 1, #tbValues do
		tbValues[nIndex] = tonumber(tbValues[nIndex]);
	end
	return {
		nOldId = tbValues[1], nNewId = tbValues[2], nExpectedEnhance = tbValues[3],
		nNewEnhanceBefore = tbValues[4], nQuotaTask = tbValues[5],
		nQuotaBefore = tbValues[6], nForceBind = tbValues[7], bHighTransfer = tbValues[8],
		nOldGenre = tbValues[9], nOldDetail = tbValues[10], nOldParticular = tbValues[11],
		nOldLevel = tbValues[12], nOldSeries = tbValues[13] - 1, nOldRefineLevel = tbValues[14],
		nOldBind = tbValues[15], nNewGenre = tbValues[16], nNewDetail = tbValues[17],
		nNewParticular = tbValues[18], nNewLevel = tbValues[19], nNewSeries = tbValues[20] - 1,
		nNewRefineLevel = tbValues[21], nNewBindBefore = tbValues[22],
	};
end

function tb:IsTransferSourceSnapshot(pItem, nRoom, tbMeta)
	return pItem and self:IsBagRoom(nRoom) == 1 and pItem.IsEquip() == 1 and
		pItem.dwId == tbMeta.nOldId and pItem.nGenre == tbMeta.nOldGenre and
		pItem.nDetail == tbMeta.nOldDetail and pItem.nParticular == tbMeta.nOldParticular and
		pItem.nLevel == tbMeta.nOldLevel and (tonumber(pItem.nSeries) or 0) == tbMeta.nOldSeries and
		(tonumber(pItem.nRefineLevel) or 0) == tbMeta.nOldRefineLevel and
		pItem.IsBind() == tbMeta.nOldBind and pItem.nEnhTimes == tbMeta.nExpectedEnhance;
end

function tb:IsTransferTargetIdentity(pItem, nRoom, tbMeta)
	return pItem and pItem.IsEquip() == 1 and pItem.dwId == tbMeta.nNewId and
		nRoom == Item.ROOM_EQUIP and
		pItem.nGenre == tbMeta.nNewGenre and pItem.nDetail == tbMeta.nNewDetail and
		pItem.nParticular == tbMeta.nNewParticular and pItem.nLevel == tbMeta.nNewLevel and
		(tonumber(pItem.nSeries) or 0) == tbMeta.nNewSeries and
		(tonumber(pItem.nRefineLevel) or 0) == tbMeta.nNewRefineLevel;
end

function tb:IsTransferTargetBefore(pItem, nRoom, tbMeta)
	return self:IsTransferTargetIdentity(pItem, nRoom, tbMeta) and
		pItem.nEnhTimes == tbMeta.nNewEnhanceBefore and pItem.IsBind() == tbMeta.nNewBindBefore;
end

function tb:IsTransferTargetApplied(pItem, nRoom, tbMeta)
	local nExpectedBind = tbMeta.nForceBind == 1 and 1 or tbMeta.nNewBindBefore;
	return self:IsTransferTargetIdentity(pItem, nRoom, tbMeta) and
		pItem.nEnhTimes == tbMeta.nExpectedEnhance and
		pItem.IsBind() == nExpectedBind;
end

function tb:QuoteKimTeRepair(pPlayer, pEquip)
	local nQuote, nAddDur, nResidualId, nResidualPoints;
	nQuote, nAddDur = Item:CalcItemRepairPrice(pEquip);
	if (nQuote and nQuote > 0 and nAddDur and nAddDur > 0) then
		for _, nRoom in ipairs(Item.BAG_ROOM or {}) do
			local tbIndexes = pPlayer.FindAllItem(nRoom) or {};
			for _, nIndex in ipairs(tbIndexes) do
				local pItem = KItem.GetItemObj(nIndex);
				if (pItem and pItem.szClass == "jinxi" and pItem.nGenre == 18 and
					pItem.nDetail == 1 and pItem.nParticular == 2 and
					pItem.nLevel >= 1 and pItem.nLevel <= 4) then
					local nPoints = pItem.GetGenInfo(1);
					if (nPoints and nPoints > 0) then
						local _, nResidualAddDur = Item:CalcItemRepairPrice(pEquip, nPoints);
						if (nResidualAddDur and nResidualAddDur > 0) then
							nResidualId = pItem.dwId;
							nResidualPoints = nPoints;
							break
						end
					end
				end
			end
			if (nResidualId) then
				break
			end
		end
	end
	return nQuote, nAddDur, nResidualId, nResidualPoints;
end

function tb:UpdateRepairEffect(szRequestId, tbEffect, nProvisionState)
	local nPhase = nProvisionState < 0 and self.EFFECT_PHASE_MUTATION_INTENT or
		self.EFFECT_PHASE_DONE;
	if (self:AppendEffect(szRequestId, tbEffect.szRole, tbEffect.szOperation,
		tbEffect.szSignature, tbEffect.nBeforeA, tbEffect.nTargetA,
		tbEffect.nBeforeB, nProvisionState, nPhase) ~= 1) then
		return 0;
	end
	tbEffect.nTargetB = nProvisionState;
	tbEffect.nPhase = nPhase;
	tbEffect.nCreatedAt = GetTime();
	self.tbEffects[szRequestId] = tbEffect;
	return 1;
end

function tb:ProcessKimTe(pPlayer, tbRow, szRequestId)
	local nEquipmentId = tonumber(tbRow[5]);
	if (not nEquipmentId or nEquipmentId < 1 or nEquipmentId > 4294967295 or
		nEquipmentId ~= math.floor(nEquipmentId)) then
		return 0, "invalid_kimte_request";
	end
	local szSignature = string.format("kimte:%.0f", nEquipmentId);
	local pEquip = self:FindPlayerEquipmentById(pPlayer, nEquipmentId);
	if (not pEquip) then
		return 0, "kimte_equipment_not_owned";
	end

	local tbEffect = self.tbEffects[szRequestId];
	if (not tbEffect) then
		local nQuote, nAddDur, nResidualId, nResidualPoints = self:QuoteKimTeRepair(pPlayer, pEquip);
		if (not nQuote or nQuote <= 0 or not nAddDur or nAddDur <= 0) then
			return 0, "kimte_equipment_not_damaged";
		end
		if (nResidualId) then
			return 0, string.format("kimte_residual_usable:%.0f:%d",
				nResidualId, nResidualPoints or 0);
		end
		tbEffect = self:EnsureEffect(szRequestId, pPlayer.szName, "REPAIR_KIMTE", szSignature,
			pEquip.nCurDur, pEquip.nMaxDur, nQuote, 0);
	else
		local szEffectError;
		tbEffect, szEffectError = self:EnsureEffect(szRequestId, pPlayer.szName,
			"REPAIR_KIMTE", szSignature, 0, 0, 0, 0);
		if (not tbEffect) then
			return 0, szEffectError;
		end
	end
	if (not tbEffect) then
		return 0, "kimte_effect_unavailable";
	end
	if (pEquip.nCurDur ~= tbEffect.nBeforeA or pEquip.nMaxDur ~= tbEffect.nTargetA) then
		return 1, string.format("kimte_equipment_changed_no_grant:%d:%d",
			pEquip.nCurDur, pEquip.nMaxDur);
	end
	if (tbEffect.nTargetB > 0) then
		return 1, "kimte_already_provisioned";
	elseif (tbEffect.nTargetB < 0) then
		return 0, "kimte_provision_state_uncertain";
	end

	local nQuote, nAddDur, nResidualId, nResidualPoints = self:QuoteKimTeRepair(pPlayer, pEquip);
	if (not nQuote or nQuote <= 0 or not nAddDur or nAddDur <= 0 or nQuote ~= tbEffect.nBeforeB) then
		return 0, "kimte_quote_changed";
	end
	if (nResidualId) then
		return 0, string.format("kimte_residual_usable:%.0f:%d",
			nResidualId, nResidualPoints or 0);
	end
	local nLevel = self.nKimTeLevel;
	if (nQuote > self.nKimTeCapacity) then
		return 0, "kimte_quote_exceeds_level3_capacity";
	end
	if (self:CanAdd(pPlayer, 18, 1, 2, nLevel, 1, 1) ~= 1) then
		return 0, "kimte_bag_full";
	end

	-- Persist authorization first. A retry never adds again from an uncertain state.
	if (self:UpdateRepairEffect(szRequestId, tbEffect, -1) ~= 1) then
		return 0, "kimte_authorization_write_failed";
	end
	local pKimTe = pPlayer.AddItem(18, 1, 2, nLevel);
	if (not pKimTe) then
		return 0, "kimte_add_failed";
	end
	pKimTe.Bind(1);
	pKimTe.SetGenInfo(1, nQuote);
	pKimTe.Sync();
	if (self:UpdateRepairEffect(szRequestId, tbEffect, 1) ~= 1) then
		return 0, "kimte_provision_receipt_failed", 1;
	end
	return 1, string.format("equipment=%.0f 18/1/2/%d points=%d item=%.0f",
		nEquipmentId, nLevel, nQuote, pKimTe.dwId), 1;
end

function tb:ProcessEnhanceTransferDirect(pPlayer, tbRow, szRequestId)
	local nOldId = tonumber(tbRow[5]);
	local nNewId = tonumber(tbRow[6]);
	local nExpectedEnhance = tonumber(tbRow[7]);
	if (not nOldId or nOldId <= 0 or nOldId > 4294967295 or
		nOldId ~= math.floor(nOldId) or not nNewId or nNewId <= 0 or
		nNewId > 4294967295 or nNewId ~= math.floor(nNewId) or nOldId == nNewId or
		not nExpectedEnhance or nExpectedEnhance ~= math.floor(nExpectedEnhance) or
		nExpectedEnhance < 1 or nExpectedEnhance > 16) then
		return 0, "invalid_enhance_transfer_request";
	end
	local tbHelper = SpecialEvent.RutCuongHoa;
	if (not tbHelper or not tbHelper.ValidateDirectTransfer or not tbHelper.RegenerateTransferTarget) then
		return 0, "enhance_transfer_helper_unavailable";
	end

	local tbEffect = self.tbEffects[szRequestId];
	local tbMeta;
	if (not tbEffect) then
		local pOld, nOldRoom = self:FindPlayerEquipmentById(pPlayer, nOldId);
		local pNew, nNewRoom = self:FindPlayerEquipmentById(pPlayer, nNewId);
		if (not pOld or not pNew) then
			return 0, "enhance_transfer_item_not_owned";
		end
		if (self:IsBagRoom(nOldRoom) ~= 1 or nNewRoom ~= Item.ROOM_EQUIP) then
			return 0, "enhance_transfer_item_room_mismatch";
		end
		Setting:SetGlobalObj(pPlayer);
		local tbContext, szValidateError = tbHelper:ValidateDirectTransfer(
			pPlayer, pOld, pNew, nExpectedEnhance);
		Setting:RestoreGlobalObj();
		if (not tbContext) then
			return 0, szValidateError or "enhance_transfer_validation_failed";
		end
		local szSignature = self:BuildTransferSignature(nOldId, nNewId,
			nExpectedEnhance, tbContext, pOld, pNew);
		tbEffect = self:EnsureEffect(szRequestId, pPlayer.szName, "ENHANCE_TRANSFER_DIRECT",
			szSignature, nOldId, nNewId, nExpectedEnhance, tbContext.nNewEnhanceBefore);
		if (not tbEffect) then
			return 0, "enhance_transfer_effect_write_failed";
		end
		tbMeta = self:ParseTransferSignature(szSignature);
	else
		if (tbEffect.szRole ~= pPlayer.szName or tbEffect.szOperation ~= "ENHANCE_TRANSFER_DIRECT" or
			tbEffect.nBeforeA ~= nOldId or tbEffect.nTargetA ~= nNewId or
			tbEffect.nBeforeB ~= nExpectedEnhance) then
			return 0, "enhance_transfer_effect_mismatch";
		end
		tbMeta = self:ParseTransferSignature(tbEffect.szSignature);
	end
	if (not tbMeta or tbMeta.nOldId ~= nOldId or tbMeta.nNewId ~= nNewId or
		tbMeta.nExpectedEnhance ~= nExpectedEnhance or
		tbMeta.nNewEnhanceBefore ~= tbEffect.nTargetB) then
		return 0, "enhance_transfer_effect_invalid";
	end

	local nPhase = tonumber(tbEffect.nPhase) or self.EFFECT_PHASE_AUTHORIZED;
	if (nPhase >= self.EFFECT_PHASE_DONE) then
		return 1, string.format("old=%.0f new=%.0f enhance=%d already_applied=1",
			nOldId, nNewId, nExpectedEnhance), 1;
	end

	local nWork = 0;
	local pNew, nNewRoom = self:FindPlayerEquipmentById(pPlayer, nNewId);
	if (not self:IsTransferTargetIdentity(pNew, nNewRoom, tbMeta)) then
		return 0, "enhance_transfer_target_changed", 1, nPhase >= self.EFFECT_PHASE_MUTATION_INTENT and 1 or 0;
	end

	if (nPhase == self.EFFECT_PHASE_AUTHORIZED) then
		local pOld, nOldRoom = self:FindPlayerEquipmentById(pPlayer, nOldId);
		if (not pOld) then
			return 0, "enhance_transfer_old_missing_before_intent";
		end
		if (self:IsBagRoom(nOldRoom) ~= 1 or not self:IsTransferTargetBefore(
			pNew, nNewRoom, tbMeta)) then
			return 0, "enhance_transfer_room_or_target_changed_before_intent";
		end
		Setting:SetGlobalObj(pPlayer);
		local tbContext, szValidateError = tbHelper:ValidateDirectTransfer(
			pPlayer, pOld, pNew, nExpectedEnhance);
		Setting:RestoreGlobalObj();
		if (not tbContext or self:BuildTransferSignature(nOldId, nNewId,
			nExpectedEnhance, tbContext, pOld, pNew) ~= tbEffect.szSignature) then
			return 0, szValidateError or "enhance_transfer_state_changed_before_intent";
		end
		if (self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_MUTATION_INTENT) ~= 1) then
			return 0, "enhance_transfer_intent_write_failed";
		end
		nPhase = self.EFFECT_PHASE_MUTATION_INTENT;
	end

	if (nPhase < self.EFFECT_PHASE_INPUT_APPLIED) then
		local pOld, nOldRoom = self:FindPlayerEquipmentById(pPlayer, nOldId);
		if (pOld) then
			if (not self:IsTransferSourceSnapshot(pOld, nOldRoom, tbMeta)) then
				return 0, "enhance_transfer_old_changed_after_intent", 1, 1;
			end
			if (pPlayer.DelItem(pOld) ~= 1 and self:FindPlayerEquipmentById(pPlayer, nOldId)) then
				return 0, "enhance_transfer_old_delete_pending", 1, 1;
			end
			nWork = nWork + 1;
		end
		if (self:FindPlayerEquipmentById(pPlayer, nOldId)) then
			return 0, "enhance_transfer_old_still_present", math.max(1, nWork), 1;
		end
		if (self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_INPUT_APPLIED) ~= 1) then
			return 0, "enhance_transfer_old_receipt_pending", math.max(1, nWork), 1;
		end
		nPhase = self.EFFECT_PHASE_INPUT_APPLIED;
	end

	pNew, nNewRoom = self:FindPlayerEquipmentById(pPlayer, nNewId);
	if (not self:IsTransferTargetIdentity(pNew, nNewRoom, tbMeta)) then
		return 0, "enhance_transfer_target_missing_after_old_deleted", math.max(1, nWork), 1;
	end
	if (nPhase < self.EFFECT_PHASE_OUTPUT_INTENT) then
		if (not self:IsTransferTargetBefore(pNew, nNewRoom, tbMeta)) then
			return 0, "enhance_transfer_target_changed_before_regenerate", math.max(1, nWork), 1;
		end
		if (self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_OUTPUT_INTENT) ~= 1) then
			return 0, "enhance_transfer_regenerate_intent_write_failed", math.max(1, nWork), 1;
		end
		nPhase = self.EFFECT_PHASE_OUTPUT_INTENT;
	end
	if (nPhase < self.EFFECT_PHASE_OUTPUT_APPLIED) then
		if (pNew.nEnhTimes ~= tbMeta.nNewEnhanceBefore and pNew.nEnhTimes ~= nExpectedEnhance) then
			return 0, "enhance_transfer_target_enhance_conflict", math.max(1, nWork), 1;
		end
		if (pNew.nEnhTimes == tbMeta.nNewEnhanceBefore and
			pNew.IsBind() ~= tbMeta.nNewBindBefore) then
			return 0, "enhance_transfer_target_bind_conflict", math.max(1, nWork), 1;
		end
		Setting:SetGlobalObj(pPlayer);
		local bApplied, szApplyError = tbHelper:RegenerateTransferTarget(
			pNew, nExpectedEnhance, tbMeta.nForceBind);
		Setting:RestoreGlobalObj();
		if (bApplied ~= 1) then
			return 0, szApplyError or "enhance_transfer_regenerate_pending", math.max(1, nWork), 1;
		end
		nWork = nWork + 1;
		if (self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_OUTPUT_APPLIED) ~= 1) then
			return 0, "enhance_transfer_regenerate_receipt_pending", math.max(1, nWork), 1;
		end
		nPhase = self.EFFECT_PHASE_OUTPUT_APPLIED;
	end
	if (not self:IsTransferTargetApplied(pNew, nNewRoom, tbMeta)) then
		return 0, "enhance_transfer_target_not_applied", math.max(1, nWork), 1;
	end

	if (tbMeta.bHighTransfer == 1 and nPhase < self.EFFECT_PHASE_QUOTA_APPLIED) then
		local nCurrentQuota = pPlayer.GetTask(tbMeta.nQuotaTask, 1);
		if (nCurrentQuota == tbMeta.nQuotaBefore) then
			pPlayer.SetTask(tbMeta.nQuotaTask, 1, tbMeta.nQuotaBefore + 1);
			nCurrentQuota = pPlayer.GetTask(tbMeta.nQuotaTask, 1);
			nWork = nWork + 1;
		end
		if (nCurrentQuota ~= tbMeta.nQuotaBefore + 1) then
			return 0, "enhance_transfer_quota_state_conflict", math.max(1, nWork), 1;
		end
		if (self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_QUOTA_APPLIED) ~= 1) then
			return 0, "enhance_transfer_quota_receipt_pending", math.max(1, nWork), 1;
		end
		nPhase = self.EFFECT_PHASE_QUOTA_APPLIED;
	end

	if (tbMeta.bHighTransfer == 1) then
		if (tbHelper:AppendTransferHistoryOnce(szRequestId, pPlayer, pNew,
			nExpectedEnhance, tbMeta.nQuotaBefore) ~= 1) then
			return 0, "enhance_transfer_history_pending", math.max(1, nWork), 1;
		end
	end
	if (self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_DONE) ~= 1) then
		return 0, "enhance_transfer_done_receipt_pending", math.max(1, nWork), 1;
	end
	return 1, string.format("old=%.0f new=%.0f enhance=%d high=%d quota_task=%d quota_before=%d",
		nOldId, nNewId, nExpectedEnhance, tbMeta.bHighTransfer,
		tbMeta.nQuotaTask, tbMeta.nQuotaBefore), math.max(1, nWork);
end

function tb:ProcessCrystalExchange(pPlayer, tbRow, szRequestId)
	local nFrom = tonumber(tbRow[5]);
	local nTo = tonumber(tbRow[6]);
	local nBind = tonumber(tbRow[7]);
	local nBatches = tonumber(tbRow[8]);
	local nSourceId = 0;
	if (#tbRow >= 10) then
		nSourceId = tonumber(tbRow[9]);
	end
	if (not nFrom or not nTo or nFrom < 1 or nFrom > 12 or nTo < 1 or nTo > 12 or
		math.abs(nFrom - nTo) ~= 1 or (nBind ~= 0 and nBind ~= 1) or not nBatches or
		nFrom ~= math.floor(nFrom) or nTo ~= math.floor(nTo) or
		nBatches ~= math.floor(nBatches) or nBatches < 1 or
		nBatches > self.nMaxExchangeBatches or not nSourceId or nSourceId < 0 or
		nSourceId ~= math.floor(nSourceId)) then
		return 0, "invalid_exchange_request";
	end
	local nInput = nBatches;
	local nOutput = nBatches * 3;
	if (nTo > nFrom) then
		nInput = nBatches * 3;
		nOutput = nBatches;
	end
	local szSignature = string.format("exchange:%d:%d:%d:%d", nFrom, nTo, nBind, nBatches);
	if (nSourceId > 0) then
		szSignature = string.format("exchange:%d:%d:%d:%d:%.0f",
			nFrom, nTo, nBind, nBatches, nSourceId);
	end
	local tbEffect = self.tbEffects[szRequestId];
	if (not tbEffect) then
		local nHaveFrom = pPlayer.GetItemCountInBags(18, 1, 114, nFrom, -1, nBind);
		if (nHaveFrom < nInput) then
			return 0, string.format("exchange_input_missing:%d:%d", nHaveFrom, nInput);
		end
		if (nSourceId > 0) then
			local pSource = self:FindPlayerBagItemById(pPlayer, nSourceId);
			if (not pSource or pSource.nGenre ~= 18 or pSource.nDetail ~= 1 or
				pSource.nParticular ~= 114 or pSource.nLevel ~= nFrom or
				pSource.IsBind() ~= nBind or (tonumber(pSource.nCount) or 1) < nInput) then
				return 0, "exchange_source_invalid";
			end
		end
		local nHaveTo = pPlayer.GetItemCountInBags(18, 1, 114, nTo, -1, nBind);
		tbEffect = self:EnsureEffect(szRequestId, pPlayer.szName, "CRYSTAL_EXCHANGE",
			szSignature, nHaveFrom, nHaveFrom - nInput, nHaveTo, nHaveTo + nOutput);
	else
		local szEffectError;
		tbEffect, szEffectError = self:EnsureEffect(szRequestId, pPlayer.szName,
			"CRYSTAL_EXCHANGE", szSignature, 0, 0, 0, 0);
		if (not tbEffect) then
			return 0, szEffectError;
		end
	end
	if (not tbEffect) then
		return 0, "exchange_effect_unavailable";
	end
	local nEffectPhase = tonumber(tbEffect.nPhase) or self.EFFECT_PHASE_AUTHORIZED;
	if (nEffectPhase >= self.EFFECT_PHASE_DONE) then
		return 1, string.format("from=%d to=%d bind=%d already_applied=1",
			nFrom, nTo, nBind), 1;
	end

	local nCurrentFrom = pPlayer.GetItemCountInBags(18, 1, 114, nFrom, -1, nBind);
	local nCurrentTo = pPlayer.GetItemCountInBags(18, 1, 114, nTo, -1, nBind);
	if (nCurrentFrom < tbEffect.nTargetA or nCurrentFrom > tbEffect.nBeforeA) then
		return 0, string.format("exchange_input_state_conflict:%d:%d:%d",
			nCurrentFrom, tbEffect.nBeforeA, tbEffect.nTargetA), 1,
			nEffectPhase >= self.EFFECT_PHASE_MUTATION_INTENT and 1 or 0;
	end
	if (nCurrentTo < tbEffect.nBeforeB or nCurrentTo > tbEffect.nTargetB) then
		return 0, string.format("exchange_output_state_conflict:%d:%d:%d",
			nCurrentTo, tbEffect.nBeforeB, tbEffect.nTargetB), 1,
			nEffectPhase >= self.EFFECT_PHASE_MUTATION_INTENT and 1 or 0;
	end
	local nWork = 0;
	local nMissingOutput = tbEffect.nTargetB - nCurrentTo;
	if (nCurrentFrom > tbEffect.nTargetA and nMissingOutput > 0 and
		tbEffect.nTargetA ~= 0 and
		self:CanAdd(pPlayer, 18, 1, 114, nTo, nBind, nMissingOutput) ~= 1) then
		return 0, "exchange_output_bag_full_before_consume", 1, 1;
	end
	if (nCurrentFrom > tbEffect.nTargetA) then
		if ((tonumber(tbEffect.nPhase) or 0) < self.EFFECT_PHASE_MUTATION_INTENT and
			self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_MUTATION_INTENT) ~= 1) then
			return 0, "exchange_consume_intent_write_failed", 1, 1;
		end
		local nRemainingInput = nCurrentFrom - tbEffect.nTargetA;
		if (nSourceId > 0) then
			local pSource = self:FindPlayerBagItemById(pPlayer, nSourceId);
			local nSourceCount = pSource and (tonumber(pSource.nCount) or 1) or 0;
			if (not pSource or pSource.nGenre ~= 18 or pSource.nDetail ~= 1 or
				pSource.nParticular ~= 114 or pSource.nLevel ~= nFrom or
				pSource.IsBind() ~= nBind or nSourceCount < nRemainingInput) then
				return 0, "exchange_source_state_conflict", math.max(1, nWork), 1;
			end
			if (nSourceCount == nRemainingInput) then
				if (pPlayer.DelItem(pSource) ~= 1) then
					return 0, "exchange_source_consume_failed", math.max(1, nWork), 1;
				end
			elseif (pSource.SetCount(nSourceCount - nRemainingInput) ~= 1) then
				return 0, "exchange_source_count_failed", math.max(1, nWork), 1;
			end
		else
			pPlayer.ConsumeItemInBags2(nRemainingInput, 18, 1, 114, nFrom, -1, nBind);
		end
		local nAfterConsume = pPlayer.GetItemCountInBags(18, 1, 114, nFrom, -1, nBind);
		nWork = nWork + math.max(0, nCurrentFrom - nAfterConsume);
		if (nAfterConsume < tbEffect.nTargetA) then
			return 0, "exchange_input_consumed_below_target", math.max(1, nWork), 1;
		elseif (nAfterConsume > tbEffect.nTargetA) then
			return 0, "exchange_input_consume_pending", math.max(1, nWork), 1;
		end
		nCurrentFrom = nAfterConsume;
	end
	if ((tonumber(tbEffect.nPhase) or 0) < self.EFFECT_PHASE_INPUT_APPLIED and
		self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_INPUT_APPLIED) ~= 1) then
		return 0, "exchange_input_receipt_pending", math.max(1, nWork), 1;
	end

	nCurrentTo = pPlayer.GetItemCountInBags(18, 1, 114, nTo, -1, nBind);
	if (nCurrentTo < tbEffect.nBeforeB or nCurrentTo > tbEffect.nTargetB) then
		return 0, "exchange_output_changed_after_consume", math.max(1, nWork), 1;
	end
	if (nCurrentTo < tbEffect.nTargetB) then
		if ((tonumber(tbEffect.nPhase) or 0) < self.EFFECT_PHASE_OUTPUT_INTENT and
			self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_OUTPUT_INTENT) ~= 1) then
			return 0, "exchange_output_intent_write_failed", math.max(1, nWork), 1;
		end
		local bAdded, nAdded, szAddError = self:AddItemsToTargetResumable(pPlayer,
			18, 1, 114, nTo, nBind, nBind, tbEffect.nTargetB);
		nWork = nWork + math.max(0, nAdded or 0);
		if (bAdded ~= 1) then
			return 0, szAddError or "exchange_output_pending", math.max(1, nWork), 1;
		end
	end
	nCurrentTo = pPlayer.GetItemCountInBags(18, 1, 114, nTo, -1, nBind);
	if (nCurrentFrom ~= tbEffect.nTargetA or nCurrentTo ~= tbEffect.nTargetB) then
		return 0, "exchange_final_state_pending", math.max(1, nWork), 1;
	end
	if (self:UpdateEffectPhase(szRequestId, tbEffect, self.EFFECT_PHASE_DONE) ~= 1) then
		return 0, "exchange_done_receipt_pending", math.max(1, nWork), 1;
	end
	return 1, string.format("from=%d to=%d bind=%d input=%d output=%d source=%.0f", nFrom, nTo,
		nBind, nInput, nOutput, nSourceId), math.max(1, nWork);
end

if (tb.nTimerId) then
	tb:Start();
end
ServerEvent:RegisterServerStartFunc(tb.Start, tb);
