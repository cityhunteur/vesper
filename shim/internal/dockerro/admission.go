package dockerro

const (
	refuseRoute   = 0
	refuseBody    = 1
	refuseUpgrade = 2
	forward       = 3
)

// admission decides which requests may reach the upstream client. Keep
// the method restriction independent of changes to the route list.
// @ requires transfers >= 0
// @ ensures (decision == forward) == ((method == "GET" || method == "HEAD") && listed && length == 0 && transfers == 0 && upgrade == "")
// @ ensures (decision == refuseRoute) == (!listed || (method != "GET" && method != "HEAD"))
// @ ensures decision != refuseRoute ==> (decision == refuseBody) == (length != 0 || transfers > 0)
// @ ensures decision != refuseRoute && decision != refuseBody ==> (decision == refuseUpgrade) == (upgrade != "")
// @ decreases
func admission(method string, listed bool, length int64, transfers int, upgrade string) (decision int) {
	if !listed || (method != "GET" && method != "HEAD") {
		return refuseRoute
	}
	if length != 0 || transfers > 0 {
		return refuseBody
	}
	if upgrade != "" {
		return refuseUpgrade
	}
	return forward
}
