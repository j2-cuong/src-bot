#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""Sinh lại 4 file CSV trong thư mục này từ dữ liệu server đang chạy.

Không có giá trị nào gõ tay: mọi thứ đọc từ $GS (Lua + setting). Chạy lại sau
mỗi lần server đổi script hoặc bảng setting, rồi commit diff — diff chính là
danh sách thay đổi mà tài liệu phase 2 cần cập nhật theo.

    python docs/phase2/data/gen-data.py [--gs "D:\\Soucre\\dev_kiemthe\\Sever\\Gameserver"]

Windows: đặt PYTHONIOENCODING=utf-8 trước khi chạy nếu console không phải UTF-8.
"""
import argparse
import csv
import glob
import io
import os
import re
import xml.etree.ElementTree as ET

DEFAULT_GS = r"D:\Soucre\dev_kiemthe\Sever\Gameserver"
OUT = os.path.dirname(os.path.abspath(__file__))

# $OLDSRC\gameworld\coregroup\include\kitemdatadef.h:118
REQ_NAME = {0: "NONE", 1: "ROUTE", 5: "LEVEL", 6: "FACTION", 7: "SERIES", 8: "SEX"}

# $OLDSRC\gameworld\coregroup\framework\kplayeritem.cpp:130 — g_anEquipPos[]
EQUIP_POS = {1: 3, 2: 3, 3: 1, 4: 7, 5: 8, 6: 6, 7: 4, 8: 2, 9: 0, 10: 5,
             11: 9, 12: 10, 13: 11, 14: 12, 15: 13, 16: 14, 17: 15, 18: 16}

# $OLDSRC\gameworld\include\api\gamedatadef.h:115 — KE_EQUIP_POSITION
POS_NAME = {0: "HEAD", 1: "BODY", 2: "BELT", 3: "WEAPON", 4: "FOOT", 5: "CUFF",
            6: "AMULET", 7: "RING", 8: "NECKLACE", 9: "PENDANT", 10: "HORSE",
            11: "MASK", 12: "BOOK", 13: "ZHEN", 14: "SIGNET", 15: "MANTLE", 16: "CHOP"}

# newplayergift.lua dùng tên hệ phái riêng, không trùng faction.xml.
# Bảng này chỉ để gắn nhãn dễ đọc cho CSV; cột nRouteId thật KHÔNG suy ra từ đây
# (xem 04-tui-tan-thu-do-ho-tro.md §4).
GIFT_LABEL = {
    "tvt": ("Thiên Vương", "Thiên Vương Thương"), "tvc": ("Thiên Vương", "Thiên vương Chùy"),
    "tld": ("Thiếu Lâm", "Thiếu Lâm Đao"), "tlb": ("Thiếu Lâm", "Thiếu Lâm Bỗng"),
    "dmtt": ("Đường Môn", "Đường Môn Tụ Tiễn"), "dmht": ("Đường Môn", "Đường Môn Hạm Tĩnh"),
    "ndd": ("Ngũ Độc", "Ngũ Độc Đao"), "ndc": ("Ngũ Độc", "Ngũ Độc Chưởng"),
    "mgk": ("Minh Giáo", "Minh Giáo Kiếm"), "mgc": ("Minh Giáo", "Minh Giáo Chùy"),
    "dtk": ("Đoàn Thị", "Đoàn Thị Kiếm"), "dtc": ("Đoàn Thị", "Đoàn Thị Chỉ"),
    "nmc": ("Nga My", "Nga My Chưởng"), "nmk": ("Nga My", "Nga My Kiếm"),
    "tyd": ("Thúy Yên", "Thúy Yên Đao"), "tyk": ("Thúy Yên", "Thúy Yên Kiếm"),
    "cbr": ("Cái Bang", "Cái Bang Rồng"), "cbb": ("Cái Bang", "Cái Bang Bỗng"),
    "tnd": ("Thiên Nhẫn", "Ma Nhẫn"), "tnt": ("Thiên Nhẫn", "Chiến Nhẫn"),
    "vdkhi": ("Võ Đang", "Võ Đang Khí"), "vdkiem": ("Võ Đang", "Võ Đang Kiếm"),
    "clk": ("Côn Lôn", "Côn Lôn Kiếm"), "cld": ("Côn Lôn", "Côn Lôn Đao"),
}

# menpaijieyinren.lua:6 và menpaizhangmenren.lua:6
JIEYINREN = {3507: 1, 3501: 2, 3513: 3, 3519: 4, 3525: 5, 3531: 6,
             3537: 7, 3543: 8, 3549: 9, 3555: 10, 3474: 11, 3480: 12}
ZHANGMENREN = {3512: 1, 3506: 2, 3518: 3, 3524: 4, 3530: 5, 3536: 6,
               3542: 7, 3548: 8, 3554: 9, 3560: 10, 3479: 11, 3500: 12}


def read_tsv(path):
    """Đọc file TSV của game: dòng 1 là tên cột, trả về (chỉ mục cột, các dòng)."""
    lines = io.open(path, encoding="utf-8", errors="replace").read().splitlines()
    if not lines:
        return {}, []
    header = lines[0].split("\t")
    return {n: i for i, n in enumerate(header)}, [ln.split("\t") for ln in lines[1:]]


def build_equip_index(gs):
    """Tra cứu (Genre, DetailType, ParticularType, Level) -> tên + điều kiện mặc."""
    index = {}
    for sub in ("general", "purple", "gold", "green"):
        for path in glob.glob(os.path.join(gs, "setting/item/001/equip", sub, "*.txt")):
            ci, rows = read_tsv(path)
            if "ParticularType" not in ci:
                continue
            for c in rows:
                if len(c) <= ci["ParticularType"]:
                    continue
                try:
                    key = (int(c[ci["Genre"]]), int(c[ci["DetailType"]]),
                           int(c[ci["ParticularType"]]), int(c[ci["Level"]]))
                except ValueError:
                    continue
                reqs = []
                for n in range(1, 7):
                    tk, vk = "ReqProp%dType" % n, "ReqProp%dValue" % n
                    if tk not in ci or ci[tk] >= len(c):
                        continue
                    t = c[ci[tk]].strip()
                    if not t or t == "0":
                        continue
                    reqs.append("%s=%s" % (REQ_NAME.get(int(t), t), c[ci[vk]].strip()))
                index[key] = {
                    "name": c[ci["Name"]].strip(),
                    "series": c[ci["Series"]].strip() if "Series" in ci else "",
                    "req": "; ".join(reqs),
                    "file": sub + "/" + os.path.basename(path),
                }
    return index


def resolve(index, args):
    row = index.get(tuple(args[:4]))
    slot = EQUIP_POS.get(args[1])
    return (row["name"] if row else "KHONG-CO-TRONG-SETTING",
            "%d/%s" % (slot, POS_NAME[slot]) if slot is not None else "",
            row["req"] if row else "",
            row["series"] if row else "",
            row["file"] if row else "")


def write_csv(name, header, rows):
    with io.open(os.path.join(OUT, name), "w", encoding="utf-8", newline="") as f:
        w = csv.writer(f)
        w.writerow(header)
        w.writerows(rows)
    print("%-34s %4d dòng" % (name, len(rows)))


def gen_factions(gs):
    """faction.xml + skill.txt -> 12 phái x 2 hệ, kèm skill đầu và cấp yêu cầu."""
    ci, rows = read_tsv(os.path.join(gs, "setting/fightskill/skill.txt"))
    skills = {}
    for c in rows[1:]:                      # dòng 2 là mô tả tiếng Việt, bỏ
        if len(c) <= ci["SkillId"]:
            continue
        try:
            skills[int(c[ci["SkillId"]])] = (c[ci["SkillName"]].strip(),
                                             c[ci["ReqLevel"]], c[ci["MaxLevel"]])
        except ValueError:
            continue

    out = []
    for f in ET.parse(os.path.join(gs, "setting/faction/faction.xml")).getroot():
        fid = int(f.get("id"))
        if fid == 0:
            continue
        for r in f.findall("route"):
            sk = r.findall("skill")
            first = int(sk[0].get("id")) if sk else 0
            name, req, mx = skills.get(first, ("", "", ""))
            out.append([fid, f.get("name").strip(), f.get("series"), f.get("sexlimit"),
                        r.get("id"), (r.get("name") or "").strip(), len(sk),
                        first, name, req, mx])
    write_csv("mon-phai-he-phai.csv",
              ["faction_id", "faction_name", "series", "sexlimit", "route_id",
               "route_name", "so_skill", "skill_dau_id", "skill_dau_ten",
               "skill_ReqLevel", "skill_MaxLevel"], out)


def gen_npcs(gs):
    """map_info/*/info.txt + maplist.txt -> vị trí Chưởng môn và Đệ tử tiếp dẫn."""
    ci, rows = read_tsv(os.path.join(gs, "setting/map/maplist.txt"))
    by_info = {}
    for c in rows[1:]:
        if len(c) <= ci["InfoFile"]:
            continue
        by_info[c[ci["InfoFile"]]] = (c[ci["TemplateId"]], c[ci["MapName"]], c[ci["MapType"]])

    out = []
    for path in glob.glob(os.path.join(gs, "setting/map/map_info/*/info.txt")):
        info_file = os.path.basename(os.path.dirname(path))
        ii, irows = read_tsv(path)
        if "NpcTemplateId" not in ii:
            continue
        for c in irows[1:]:
            if len(c) <= ii["NpcTemplateId"]:
                continue
            try:
                tpl = int(c[ii["NpcTemplateId"]])
            except ValueError:
                continue
            if tpl not in JIEYINREN and tpl not in ZHANGMENREN:
                continue
            role = "jieyinren" if tpl in JIEYINREN else "zhangmenren"
            fid = JIEYINREN.get(tpl) or ZHANGMENREN.get(tpl)
            mp = by_info.get(info_file, ("?", "?", "?"))
            mx, my = c[ii["XPos"]], c[ii["YPos"]]
            try:                              # info.txt là MPS; 32 MPS = 1 ô
                cx, cy = int(mx) // 32, int(my) // 32
            except ValueError:
                cx = cy = ""
            out.append([role, fid, tpl, c[ii["NpcName"]], mp[0], mp[1], mp[2],
                        info_file, mx, my, cx, cy])
    out.sort(key=lambda r: (r[0], r[1], str(r[4])))
    write_csv("npc-mon-phai.csv",
              ["vai_tro", "faction_id", "npc_template_id", "npc_name", "map_id",
               "map_name", "map_type", "info_file", "XPos_MPS", "YPos_MPS",
               "cell_x", "cell_y"], out)


def gen_gear_2082(gs, index):
    """HoTroTanThu9x.lua — nhánh if có nFaction/nRouteId tường minh."""
    src = io.open(os.path.join(gs, "script/KiemThePhucHung/HoTroTanThu9x.lua"),
                  encoding="utf-8").read().splitlines()
    out, cur = [], None
    for i, ln in enumerate(src, 1):
        m = re.search(r"nSex\s*==\s*(\d).*?nFaction\s*==\s*(\d+).*?nRouteId\s*==\s*(\d+)", ln)
        if m:
            note = re.search(r"--\s*(.*)$", ln)
            cur = (m.group(2), m.group(3), m.group(1), note.group(1).strip() if note else "")
            continue
        add = re.search(r"me\.AddItem\(([^)]*)\)", ln)
        if add and cur:
            args = [int(x.strip()) for x in add.group(1).split(",")]
            out.append(list(cur) + ["|".join(map(str, args))] + list(resolve(index, args)) + [i])
    write_csv("gear-tui-qua-ho-tro-2082.csv",
              ["faction_id", "route_id", "sex", "chu_thich_lua", "AddItem_args",
               "ten_vat_pham", "o_trang_bi", "yeu_cau_mac", "series_template",
               "file_setting", "dong_lua"], out)


def gen_gear_351(gs, index):
    """newplayergift.lua — nhánh chọn bằng tên menu, KHÔNG có nFaction/nRouteId."""
    src = io.open(os.path.join(gs, "script/event/minievent/newplayergift.lua"),
                  encoding="utf-8").read().splitlines()
    out, cur, sex = [], None, "ca-hai"
    for i, ln in enumerate(src, 1):
        fn = re.match(r"^function tbGift:(\w+)\(\)", ln)
        if fn:
            cur = fn.group(1) if fn.group(1) in GIFT_LABEL else None
            sex = "ca-hai"
            continue
        if cur is None:
            continue
        ms = re.search(r"nSex\s*==\s*(\d)", ln)
        if ms:
            sex = ms.group(1)
            continue
        add = re.search(r"me\.AddItem\(([^)]*)\)", ln)
        if add:
            args = [int(x.strip()) for x in add.group(1).split(",")]
            out.append([cur, GIFT_LABEL[cur][0], GIFT_LABEL[cur][1], sex,
                        "|".join(map(str, args))] + list(resolve(index, args)) + [i])
    write_csv("gear-tui-tan-thu-351.csv",
              ["ham_lua", "menu_mon_phai", "menu_he_phai", "sex", "AddItem_args",
               "ten_vat_pham", "o_trang_bi", "yeu_cau_mac", "series_template",
               "file_setting", "dong_lua"], out)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--gs", default=DEFAULT_GS, help="thư mục Gameserver ($GS)")
    gs = ap.parse_args().gs
    index = build_equip_index(gs)
    print("đã nạp %d dòng trang bị từ setting" % len(index))
    gen_factions(gs)
    gen_npcs(gs)
    gen_gear_2082(gs, index)
    gen_gear_351(gs, index)


if __name__ == "__main__":
    main()
