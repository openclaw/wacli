package main

import "github.com/openclaw/wacli/internal/guard"

// delegateLocalKinds are delegated requests that change nothing other people
// can see.
var delegateLocalKinds = map[string]bool{
	mediaDownloadKind:     true,
	presenceSubscribeKind: true,
	contactsCheckKind:     true,
}

// delegateWriteGate re-checks the write mode in the running sync for every
// delegated request: the socket also takes requests that never went through
// the CLI's own gate. With writes off, every outbound request is refused. It
// cannot ask the user, so in "ask" it trusts that the CLI asked (closing that
// needs signed approvals; see FORK.md, threat model).
func delegateWriteGate(kind string) error {
	if delegateLocalKinds[kind] {
		return nil
	}
	st, _ := guard.Load()
	if st.Mode == guard.Off {
		return &guard.Error{Code: guard.ExitWritesOff, Reason: "writes_off", Msg: "writes to WhatsApp are off; only the user can change that"}
	}
	return nil
}
