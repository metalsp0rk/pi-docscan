package jobs

// State is a job's lifecycle state. The values are the exact strings the
// specification names, and they are what the database stores (spec § How a
// scan runs): the happy path is
//
//	captured → processing → ready → uploading → uploaded
//
// queued replaces uploading when the destination cannot be reached and the
// error is retryable, failed is terminal for errors a retry will not fix,
// and discarded is the person's choice.
type State string

// The spec's state strings. Do not invent synonyms (spec § Terms).
const (
	Captured   State = "captured"
	Processing State = "processing"
	Ready      State = "ready"
	Uploading  State = "uploading"
	Queued     State = "queued"
	Uploaded   State = "uploaded"
	Failed     State = "failed"
	Discarded  State = "discarded"
)

// transitions is the state machine as an allowed-successors table. Discarded
// is not in it: the person may discard from any non-terminal state, which
// CanTransition handles as a rule of its own. Terminal states are absent:
// nothing follows them.
//
// Failed is reachable from every non-terminal state: the spec reserves it
// for "errors that a retry will not fix" (§ How a scan runs) without
// limiting it to the upload phase, and its own error codes prove the
// earlier phases can fail too (spool_full is listed in § Errors the person
// sees as a stable internal code).
var transitions = map[State][]State{
	Captured:   {Processing, Failed},
	Processing: {Ready, Failed},
	Ready:      {Uploading, Failed},
	Uploading:  {Uploaded, Queued, Failed},
	Queued:     {Uploading, Failed},
}

var allStates = []State{
	Captured, Processing, Ready, Uploading, Queued, Uploaded, Failed, Discarded,
}

// IsTerminal reports whether s is one of uploaded, failed, or discarded.
func IsTerminal(s State) bool {
	return s == Uploaded || s == Failed || s == Discarded
}

// IsValid reports whether s is one of the spec's exact state strings.
func IsValid(s State) bool {
	for _, v := range allStates {
		if v == s {
			return true
		}
	}
	return false
}

// CanTransition reports whether the state machine allows from → to.
//
// Re-asserting the current state is allowed: state is stored before each
// transition that would matter after a power loss (spec § How a scan runs),
// so the same state can legitimately be written twice around a crash, and
// refusing the second write would make callers read-before-write everywhere.
func CanTransition(from, to State) bool {
	if !IsValid(from) || !IsValid(to) {
		return false
	}
	if from == to {
		return true
	}
	if to == Discarded {
		return !IsTerminal(from)
	}
	if IsTerminal(from) {
		return false
	}
	for _, next := range transitions[from] {
		if next == to {
			return true
		}
	}
	return false
}
