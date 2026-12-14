package authz

// The Gobra contracts below formally verify the container-runtime volume
// ownership transition predicate (T-AZ-3) and the vesper create escape
// rejection predicate (T-AZ-2).

// volumeTransitionAllowed decides whether a container of runtime `isVesper`
// may create (`!isStart`) or start (`isStart`) with a named volume whose
// current state is `(owned, vesperStored, otherStored)`.
//
// @ requires !(vesperStored && otherStored)
// @ requires owned ==> !otherStored
// @ ensures ok == ((isVesper && (owned || !otherStored)) || (!isVesper && !owned && (isStart || !vesperStored)))
// @ ensures ok && isVesper && !isStart ==> !(true && otherStored) && (owned ==> !otherStored)
// @ ensures ok && !isVesper && !isStart ==> !(vesperStored && true) && (owned ==> !true)
// @ ensures ok && isVesper && isStart ==> !(vesperStored && otherStored) && (true ==> !otherStored)
// @ ensures ok && !isVesper && isStart ==> !(vesperStored && otherStored) && !owned
// @ decreases
func volumeTransitionAllowed(isVesper, isStart, owned, vesperStored, otherStored bool) (ok bool) {
	if isVesper {
		return owned || !otherStored
	}
	if isStart {
		return !owned
	}
	return !owned && !vesperStored
}

// vesperCreateAllowed decides whether a decoded vesper container create request
// is free of every prohibited host-escape vector (T-AZ-2).
//
// @ requires namedVols >= 0 && netCount >= 0
// @ ensures ok == (!badUserns && !privileged && !hasDevices && !roRootfs && !hasVolsFrom && !badBind && !rawVolBind && !directROSock && namedVols <= 8 && !hostOrCtrNet && !badNSMode && netCount <= 4 && !hostEP && !nonArm64 && !badVolDriver)
// @ decreases
func vesperCreateAllowed(
	badUserns, privileged, hasDevices, roRootfs, hasVolsFrom bool,
	badBind, rawVolBind, directROSock bool,
	namedVols int,
	hostOrCtrNet, badNSMode bool,
	netCount int,
	hostEP, nonArm64, badVolDriver bool,
) (ok bool) {
	if badUserns || privileged || hasDevices || roRootfs || hasVolsFrom {
		return false
	}
	if badBind || rawVolBind || directROSock || namedVols > 8 {
		return false
	}
	if hostOrCtrNet || badNSMode || netCount > 4 || hostEP || nonArm64 || badVolDriver {
		return false
	}
	return true
}
