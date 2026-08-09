package main

import (
	"flag"
	"fmt"
	"os"

	"kiemthe/bot-platform/bot-runtime/gsactivity"
)

const maximumScheduleBytes = 1 << 20

func main() {
	path := flag.String("file", "", "path to an activity schedule JSON file")
	flag.Parse()
	if *path == "" {
		fatal("schedule file is required")
	}

	info, err := os.Stat(*path)
	if err != nil {
		fatal("stat schedule: %v", err)
	}
	if info.Size() > maximumScheduleBytes {
		fatal("schedule exceeds %d bytes", maximumScheduleBytes)
	}

	data, err := os.ReadFile(*path)
	if err != nil {
		fatal("read schedule: %v", err)
	}
	schedule, err := gsactivity.ParseScheduleJSON(data)
	if err != nil {
		fatal("invalid schedule: %v", err)
	}

	occurrences := 0
	for _, activity := range schedule.Activities {
		occurrences += len(activity.Occurrences)
	}
	fmt.Printf("SCHEDULE_OK revision=%d timezone=%q activities=%d occurrences=%d\n",
		schedule.Revision, schedule.Timezone, len(schedule.Activities), occurrences)
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "SCHEDULE_ERROR "+format+"\n", args...)
	os.Exit(1)
}
