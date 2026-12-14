package runtime

// FreeDiskMB is not measured on Windows, which is a development host
// only. The deploy disk guard is skipped there.
func FreeDiskMB(string) (int64, bool) { return 0, false }
