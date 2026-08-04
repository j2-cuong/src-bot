-- date:12/8
-- by:iDoctor
-------------------------------------------------------
SpecialEvent.RutCuongHoa = SpecialEvent.RutCuongHoa or {};
local tbRutCuongHoa = SpecialEvent.RutCuongHoa;

tbRutCuongHoa.TASK_NON = 3121;
tbRutCuongHoa.TASK_AO = 3122;
tbRutCuongHoa.TASK_LUNG = 3123;
tbRutCuongHoa.TASK_TAY = 3124;
tbRutCuongHoa.TASK_GIAY = 3125;
tbRutCuongHoa.TASK_PHU = 3126;
tbRutCuongHoa.TASK_BOI = 3127;
tbRutCuongHoa.TASK_NHAN = 3128;
tbRutCuongHoa.TASK_LIEN = 3129;
tbRutCuongHoa.TASK_VU = 3130;

tbRutCuongHoa.szHistoryFile = "\\script\\iDoctor\\BuaCuongHoa\\LichSuCuongHoa.txt";

-- slotKey is the real equipment slot. Weapon detail 1 and 2 share one slot.
tbRutCuongHoa.tbSlotPolicy = {
	[1] = { szSlotKey = "weapon", szName = "Vũ Khí", nTask = 3130, nScroll = 20400, szClass = "weapon" },
	[2] = { szSlotKey = "weapon", szName = "Vũ Khí", nTask = 3130, nScroll = 20400, szClass = "weapon" },
	[3] = { szSlotKey = "body", szName = "Áo", nTask = 3122, nScroll = 20401, szClass = "armor" },
	[4] = { szSlotKey = "ring", szName = "Nhẫn", nTask = 3128, nScroll = 20402, szClass = "accessory" },
	[5] = { szSlotKey = "necklace", szName = "Liên", nTask = 3129, nScroll = 20402, szClass = "accessory" },
	[6] = { szSlotKey = "amulet", szName = "Phù", nTask = 3126, nScroll = 20402, szClass = "accessory" },
	[7] = { szSlotKey = "foot", szName = "Giày", nTask = 3125, nScroll = 20401, szClass = "armor" },
	[8] = { szSlotKey = "belt", szName = "Lưng", nTask = 3123, nScroll = 20401, szClass = "armor" },
	[9] = { szSlotKey = "head", szName = "Nón", nTask = 3121, nScroll = 20401, szClass = "armor" },
	[10] = { szSlotKey = "cuff", szName = "Tay", nTask = 3124, nScroll = 20401, szClass = "armor" },
	[11] = { szSlotKey = "pendant", szName = "Bội", nTask = 3127, nScroll = 20402, szClass = "accessory" },
};

function tbRutCuongHoa:GetSlotPolicy(nDetail)
	return self.tbSlotPolicy[tonumber(nDetail) or 0];
end

-- Keep the deployed recharge-to-quota table in one place. The 25,000..39,999
-- gap is intentionally preserved until the server owner changes that policy.
function tbRutCuongHoa:GetQuotaTotal(nRecharge)
	nRecharge = tonumber(nRecharge) or 0;
	if (nRecharge >= 3000 and nRecharge < 5000) then
		return 1;
	elseif (nRecharge >= 5000 and nRecharge < 8000) then
		return 2;
	elseif (nRecharge >= 8000 and nRecharge < 12000) then
		return 3;
	elseif (nRecharge >= 12000 and nRecharge < 15000) then
		return 4;
	elseif (nRecharge >= 15000 and nRecharge < 18000) then
		return 5;
	elseif (nRecharge >= 18000 and nRecharge < 22000) then
		return 6;
	elseif (nRecharge >= 22000 and nRecharge < 25000) then
		return 7;
	elseif (nRecharge >= 40000 and nRecharge < 45000) then
		return 8;
	elseif (nRecharge >= 45000 and nRecharge < 50000) then
		return 9;
	elseif (nRecharge >= 50000 and nRecharge < 55000) then
		return 10;
	elseif (nRecharge >= 55000 and nRecharge < 60000) then
		return 11;
	elseif (nRecharge >= 60000 and nRecharge < 65000) then
		return 12;
	elseif (nRecharge >= 65000 and nRecharge < 70000) then
		return 13;
	elseif (nRecharge >= 70000 and nRecharge < 75000) then
		return 14;
	elseif (nRecharge >= 75000 and nRecharge < 80000) then
		return 15;
	elseif (nRecharge >= 80000 and nRecharge < 120000) then
		return 16;
	elseif (nRecharge >= 120000 and nRecharge < 150000) then
		return 17;
	elseif (nRecharge >= 150000) then
		return 18;
	end
	return 0;
end

function tbRutCuongHoa:GetRechargeThreshold()
	if (Item.tbBotOperations and Item.tbBotOperations.GetEnhanceTransferRechargeThreshold) then
		return Item.tbBotOperations:GetEnhanceTransferRechargeThreshold();
	end
	return 0;
end

function tbRutCuongHoa:IsSupportedEquipGenre(nGenre)
	return nGenre == 1 or nGenre == 2 or nGenre == 4;
end

-- This mirrors the actual 12..16 scroll scripts. Do not replace nRefineLevel
-- with nStrengthen: they are different server item properties.
function tbRutCuongHoa:CanApplyTransferLevel(pEquip, nEnhance)
	nEnhance = tonumber(nEnhance) or 0;
	if (not pEquip or pEquip.IsEquip() ~= 1) then
		return 0, "transfer_target_not_equipment";
	end
	local tbPolicy = self:GetSlotPolicy(pEquip.nDetail);
	if (not tbPolicy or nEnhance < 12 or nEnhance > 16) then
		return 0, "transfer_target_level_not_supported";
	end
	if (tbPolicy.szClass == "weapon") then
		if (pEquip.nGenre ~= 2 and pEquip.nGenre ~= 4) then
			return 0, "transfer_weapon_genre_blocked";
		end
		local nMinimum = 7;
		if (nEnhance >= 13) then
			nMinimum = 9;
		end
		if (nEnhance >= 15) then
			nMinimum = 10;
		end
		if (pEquip.nLevel < nMinimum) then
			return 0, "transfer_weapon_level_too_low";
		end
	elseif (tbPolicy.szClass == "armor") then
		if (not self:IsSupportedEquipGenre(pEquip.nGenre)) then
			return 0, "transfer_armor_genre_blocked";
		end
		local nMinimum = nEnhance == 12 and 7 or 10;
		if (pEquip.nLevel < nMinimum) then
			return 0, "transfer_armor_level_too_low";
		end
		if (nEnhance >= 15 and (tonumber(pEquip.nRefineLevel) or 0) < 1) then
			return 0, "transfer_armor_refine_required";
		end
	elseif (tbPolicy.szClass == "accessory") then
		if (not self:IsSupportedEquipGenre(pEquip.nGenre)) then
			return 0, "transfer_accessory_genre_blocked";
		end
		if (nEnhance == 12 and pEquip.nLevel < 7) then
			return 0, "transfer_accessory_level_too_low";
		elseif (nEnhance == 13 and pEquip.nLevel < 10 and
			(tonumber(pEquip.nRefineLevel) or 0) < 1) then
			return 0, "transfer_accessory_13_requirement_missing";
		elseif (nEnhance >= 14 and pEquip.nLevel < 10) then
			return 0, "transfer_accessory_level_too_low";
		end
		if (nEnhance >= 15 and (tonumber(pEquip.nRefineLevel) or 0) < 1) then
			return 0, "transfer_accessory_refine_required";
		end
	end
	return 1;
end

function tbRutCuongHoa:ValidateDirectTransfer(pPlayer, pOld, pNew, nExpectedEnhance)
	nExpectedEnhance = tonumber(nExpectedEnhance) or 0;
	if (not pPlayer or not pOld or not pNew or pOld.dwId == pNew.dwId) then
		return nil, "transfer_item_missing_or_duplicate";
	end
	if (pOld.IsEquip() ~= 1 or pNew.IsEquip() ~= 1) then
		return nil, "transfer_item_not_equipment";
	end
	if (nExpectedEnhance < 1 or nExpectedEnhance > 16 or pOld.nEnhTimes ~= nExpectedEnhance) then
		return nil, "transfer_old_enhance_mismatch";
	end
	if (pNew.nEnhTimes >= nExpectedEnhance) then
		return nil, "transfer_target_not_lower";
	end
	local tbOldPolicy = self:GetSlotPolicy(pOld.nDetail);
	local tbNewPolicy = self:GetSlotPolicy(pNew.nDetail);
	if (not tbOldPolicy or not tbNewPolicy or tbOldPolicy.szSlotKey ~= tbNewPolicy.szSlotKey) then
		return nil, "transfer_slot_mismatch";
	end
	if (not self:IsSupportedEquipGenre(pOld.nGenre) or not self:IsSupportedEquipGenre(pNew.nGenre)) then
		return nil, "transfer_genre_blocked";
	end
	local nMaximum = Item:CalcMaxEnhanceTimes(pNew);
	if (not nMaximum or nMaximum < nExpectedEnhance) then
		return nil, "transfer_target_max_enhance_too_low";
	end

	local tbResult = {
		tbPolicy = tbOldPolicy,
		nNewEnhanceBefore = pNew.nEnhTimes,
		nOldBind = pOld.IsBind(),
		nForceBind = pOld.IsBind() == 1 and 1 or 0,
		nQuotaBefore = 0,
		nQuotaTotal = 0,
		nRecharge = pPlayer.GetTask(3028, 1),
		nThreshold = 0,
		bHighTransfer = nExpectedEnhance >= 12 and 1 or 0,
	};
	if (tbResult.bHighTransfer == 1) then
		local bTargetOK, szTargetError = self:CanApplyTransferLevel(pNew, nExpectedEnhance);
		if (bTargetOK ~= 1) then
			return nil, szTargetError;
		end
		tbResult.nThreshold = self:GetRechargeThreshold();
		if (tbResult.nThreshold <= 0 or tbResult.nRecharge < tbResult.nThreshold) then
			return nil, "transfer_recharge_threshold_not_met";
		end
		tbResult.nQuotaTotal = self:GetQuotaTotal(tbResult.nRecharge);
		tbResult.nQuotaBefore = pPlayer.GetTask(tbOldPolicy.nTask, 1);
		if (tbResult.nQuotaTotal <= 0 or tbResult.nQuotaBefore >= tbResult.nQuotaTotal) then
			return nil, "transfer_slot_quota_exhausted";
		end
		-- The legacy scroll is bound, so the direct high transfer must bind too.
		tbResult.nForceBind = 1;
	end
	return tbResult;
end

function tbRutCuongHoa:RegenerateTransferTarget(pEquip, nEnhance, nForceBind)
	if (not pEquip or pEquip.IsEquip() ~= 1) then
		return 0, "transfer_target_missing";
	end
	if (pEquip.nEnhTimes ~= nEnhance) then
		pEquip.Regenerate(
			pEquip.nGenre,
			pEquip.nDetail,
			pEquip.nParticular,
			pEquip.nLevel,
			pEquip.nSeries,
			nEnhance,
			pEquip.nLucky,
			pEquip.GetGenInfo(),
			0,
			pEquip.dwRandSeed,
			0
		);
		if (pEquip.nEnhTimes ~= nEnhance) then
			return 0, "transfer_target_regenerate_failed";
		end
	end
	if (nForceBind == 1 and pEquip.IsBind() ~= 1) then
		if (pEquip.Bind(1) ~= 1 and pEquip.IsBind() ~= 1) then
			return 0, "transfer_target_bind_failed";
		end
		Spreader:OnItemBound(pEquip);
	end
	return 1;
end

function tbRutCuongHoa:AppendTransferHistoryOnce(szRequestId, pPlayer, pEquip, nEnhance, nQuotaBefore)
	local szCurrent = KFile.ReadTxtFile(self.szHistoryFile) or "";
	local szMarker = "BOTREQ="..szRequestId;
	if (string.find(szCurrent, szMarker, 1, true)) then
		return 1;
	end
	local szLine = string.format("%s\t%s\t%d\t%d\t%s\n",
		pPlayer.szName, pEquip.szName, nEnhance, nQuotaBefore or 0, szMarker);
	return KFile.AppendFile(self.szHistoryFile, szLine);
end

function tbRutCuongHoa:OnDialog()
	if (me.CountFreeBagCell() < 3) then
		Dialog:Say("Kiểm tra hành trang không đủ 3 ô trống");
		return 0;
	end
	if (me.IsAccountLock() ~= 0) then
		Dialog:Say("Hãy mở khóa rương!");
		return 0;
	end
	local nRequired = self:GetRechargeThreshold();
	if (nRequired <= 0) then
		Dialog:Say("Bot operation policy is missing EnhanceTransferRechargeThreshold");
		return 0;
	end
	local nRecharge = me.GetTask(3028, 1);
	if (nRecharge < nRequired) then
		Dialog:Say("Tính năng này chỉ dành cho người chơi đạt mốc tích lũy rút <color=cyan>"..nRequired.." vạn đồng<color> trở lên");
		return 0;
	end
	Dialog:Say("Tính năng rút cường hóa Trang bị Kiếm Thế", {
		{"<color=cyan>Ta muốn rút cường hóa<color>", self.OkRutCuong, self},
		{"Kiểm tra lượt rút cường hóa", self.CheckRutCuong, self},
		{"Khi khác ta tới"},
	});
end

function tbRutCuongHoa:OkRutCuong()
	Dialog:OpenGift("Trang bị cần rút cường hóa", nil, {self.RutCuongNgay, self});
end

function tbRutCuongHoa:RutCuongNgay(tbItemObj)
	local nCount = 0;
	local pEquip;
	for i = 1, #tbItemObj do
		nCount = nCount + tbItemObj[i][1].nCount;
		pEquip = tbItemObj[i][1];
	end
	if (nCount ~= 1 or not pEquip or pEquip.IsEquip() ~= 1) then
		me.Msg("<color=yellow>Mỗi lần rút chỉ được bỏ vào 1 trang bị<color>");
		return 0;
	end
	if (not self:IsSupportedEquipGenre(pEquip.nGenre) or pEquip.nEnhTimes < 12 or pEquip.nEnhTimes > 16) then
		Dialog:Say("Trang bị cường hóa 12 đến 16 mới được rút");
		return 0;
	end
	local tbPolicy = self:GetSlotPolicy(pEquip.nDetail);
	if (not tbPolicy) then
		me.Msg("<color=yellow>Hiện tại không thể rút cường hóa trang bị này, hãy liên hệ GM<color>");
		return 0;
	end
	local nRequired = self:GetRechargeThreshold();
	local nRecharge = me.GetTask(3028, 1);
	if (nRequired <= 0 or nRecharge < nRequired) then
		Dialog:Say("Chưa đạt mốc tích lũy rút cường hóa");
		return 0;
	end
	local nQuota = self:GetQuotaTotal(nRecharge);
	local nUsed = me.GetTask(tbPolicy.nTask, 1);
	if (nQuota <= 0 or nUsed >= nQuota) then
		me.Msg("<color=yellow>Lượt rút cường hóa "..tbPolicy.szName.." của bạn đã hết<color>");
		return 0;
	end

	local pScroll = me.AddItem(18, 1, tbPolicy.nScroll, pEquip.nEnhTimes);
	if (not pScroll) then
		me.Msg("<color=yellow>Không thể tạo bùa chuyển cường hóa<color>");
		return 0;
	end
	if (me.DelItem(pEquip) ~= 1) then
		me.DelItem(pScroll);
		me.Msg("<color=yellow>Không thể xóa trang bị cũ, thao tác đã hủy<color>");
		return 0;
	end
	me.SetTask(tbPolicy.nTask, 1, nUsed + 1);
	return 1;
end

function tbRutCuongHoa:CheckRutCuong()
	local nQuota = self:GetQuotaTotal(me.GetTask(3028, 1));
	local tbOrder = {9, 3, 8, 10, 7, 1, 5, 4, 11, 6};
	local tbLines = {};
	for _, nDetail in ipairs(tbOrder) do
		local tbPolicy = self:GetSlotPolicy(nDetail);
		local nRemain = math.max(0, nQuota - me.GetTask(tbPolicy.nTask, 1));
		tbLines[#tbLines + 1] = string.format("Lượt rút %s còn: <color=cyan>%d<color>", tbPolicy.szName, nRemain);
	end
	Dialog:Say(table.concat(tbLines, "\n"), {
		{"Trở lại", self.OnDialog, self},
		{"Kết thúc đối thoại"},
	});
end
