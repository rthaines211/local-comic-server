package server

func init() {
	seenGo = func(f func()) { f() }
	SetSettling(0, 0) // the tests make their comics just before a scan
}
