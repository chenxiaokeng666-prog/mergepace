package launcher

// Starts through a waiting-worker launcher are delivered with an
// acknowledgement (docs/design/launch/README.md, "Delivery with
// acknowledgement"; #470). Their state is kept with the start, so it
// survives a restart:
//
//	offered → answered (one worker's wait got it) → sent (that worker confirmed)
//	answered with no confirmation in time → offered again, for the next worker
//	after MaxOffers answers with no confirmation, or nobody took it → failed
//
// A failed one started nothing: it frees its place in the daily budget and
// the dispatcher may decide again.

// OfferState is where a start through a waiting-worker launcher is.
type OfferState string

// The offer states.
const (
	OfferNone     OfferState = ""         // not a waiting-worker start
	OfferOffered  OfferState = "offered"  // waiting for a worker
	OfferAnswered OfferState = "answered" // written to one worker's wait; waiting for its confirmation
	OfferSent     OfferState = "sent"     // the worker confirmed: it has its start key
	OfferFailed   OfferState = "failed"   // no worker confirmed it
)

// MaxOffers is how many times a start is answered to a waiting worker
// before it fails.
const MaxOffers = 2

// Live reports whether a start in state o may still go to a worker.
func (o OfferState) Live() bool { return o == OfferOffered || o == OfferAnswered }

// Result is the start result that goes with o: sent and failed are final,
// the others are still pending.
func (o OfferState) Result() Result {
	switch o {
	case OfferSent:
		return ResultSent
	case OfferFailed:
		return ResultFailed
	}
	return ResultPending
}
