// Command mapdatapack appends an authenticated, per-build encrypted map
// database to loginprobe.exe.
package main

import (
	"encoding/hex"
	"flag"
	"fmt"
	"os"

	"kiemthe/bot-platform/bot-runtime/mapdata"
)

func main() {
	database := flag.String("db", "mapdata.db", "source SQLite map database")
	executable := flag.String("exe", "loginprobe.exe", "target executable")
	verify := flag.Bool("verify", false, "verify and open an already protected executable")
	verifyRaw := flag.Bool("verify-raw", false, "verify and open a raw SQLite map database")
	flag.Parse()
	if *verify && *verifyRaw {
		fmt.Fprintln(os.Stderr, "MAPDATAVERIFY_ERROR error=\"choose either -verify or -verify-raw\"")
		os.Exit(2)
	}
	if *verifyRaw {
		verifyRawDatabase(*database)
		return
	}
	if *verify {
		verifyExecutable(*executable)
		return
	}

	info, err := mapdata.AppendProtectedDatabase(*executable, *database)
	if err != nil {
		fmt.Fprintf(os.Stderr, "MAPDATAPACK_ERROR error=%q\n", err)
		os.Exit(1)
	}
	fmt.Printf("MAPDATAPACK_OK plain_bytes=%d protected_bytes=%d sha256=%s executable_sha256=%s key_id=%s executable=%q\n",
		info.PlainBytes, info.ProtectedBytes, hex.EncodeToString(info.SHA256[:]),
		hex.EncodeToString(info.ExecutableSHA256[:]), hex.EncodeToString(info.KeyID[:]), *executable)
}

func verifyRawDatabase(database string) {
	library, stats, err := mapdata.OpenLibrary(database, 1)
	if err != nil {
		fmt.Fprintf(os.Stderr, "MAPDATARAWVERIFY_ERROR error=%q\n", err)
		os.Exit(1)
	}
	if err := library.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "MAPDATARAWVERIFY_ERROR error=%q\n", err)
		os.Exit(1)
	}
	fmt.Printf("MAPDATARAWVERIFY_OK maps=%d resources=%d traps=%d manifest=%s database=%q\n",
		stats.Maps, stats.Resources, stats.Traps, stats.Manifest, database)
}

func verifyExecutable(executable string) {
	library, stats, info, err := mapdata.OpenProtectedLibrary(executable, 1)
	if err != nil {
		fmt.Fprintf(os.Stderr, "MAPDATAVERIFY_ERROR error=%q\n", err)
		os.Exit(1)
	}
	if err := library.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "MAPDATAVERIFY_ERROR error=%q\n", err)
		os.Exit(1)
	}
	fmt.Printf("MAPDATAVERIFY_OK plain_bytes=%d protected_bytes=%d sha256=%s key_id=%s maps=%d resources=%d traps=%d executable=%q\n",
		info.PlainBytes, info.ProtectedBytes, hex.EncodeToString(info.SHA256[:]),
		hex.EncodeToString(info.KeyID[:]), stats.Maps, stats.Resources, stats.Traps, executable)
}
