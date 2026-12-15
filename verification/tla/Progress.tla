---------------------------- MODULE Progress ----------------------------
\* Temporal liveness and fairness model for SYS-10 (T-DRO-3, T-DRO-4,
\* T-VPD-2, T-MEM-2): proves slot reclamation under grace timers, starvation
\* freedom for finite HTTP and agent control requests under saturated streams
\* and leases, and deadlock-free lock progress under strict lock-rank order.
EXTENDS Naturals

CONSTANTS GraceReclaims, EnforceStreamCap, EnforceControlReserve, EnforceLockOrder

Streams == {1, 2}
MaxSlots == 2
MaxStreams == 1
AgentMax == 2
ControlReserve == 1

VARIABLES stream, finiteReq, leases, ctrlReq, w1, w2

vars == <<stream, finiteReq, leases, ctrlReq, w1, w2>>

StreamSlots ==
    (IF stream[1] = "free" THEN 0 ELSE 1) +
    (IF stream[2] = "free" THEN 0 ELSE 1)

FiniteSlots == IF finiteReq = "active" THEN 1 ELSE 0
ActiveSlots == StreamSlots + FiniteSlots

CtrlSlots == IF ctrlReq = "active" THEN 1 ELSE 0
AgentUsed == leases + CtrlSlots

WarmHeld == w1 \in {"hold_warm", "hold_both"} \/ w2 \in {"hold_warm", "hold_both"}
MemHeld  == w1 = "hold_both" \/ w2 \in {"hold_mem", "hold_both"}

Init ==
    /\ stream = [s \in Streams |-> "free"]
    /\ finiteReq = "idle"
    /\ leases = 0
    /\ ctrlReq = "idle"
    /\ w1 = "idle"
    /\ w2 = "idle"

\* --- T-DRO-3 & T-DRO-4: stream caps, grace reclamation, finite request progress ---
OpenStream(s) ==
    /\ stream[s] = "free"
    /\ ActiveSlots < MaxSlots
    /\ (EnforceStreamCap => StreamSlots < MaxStreams)
    /\ stream' = [stream EXCEPT ![s] = "open"]
    /\ UNCHANGED <<finiteReq, leases, ctrlReq, w1, w2>>

StreamDisconnect(s) ==
    /\ stream[s] = "open"
    /\ stream' = [stream EXCEPT ![s] = "gone"]
    /\ UNCHANGED <<finiteReq, leases, ctrlReq, w1, w2>>

GraceReclaim(s) ==
    /\ GraceReclaims
    /\ stream[s] = "gone"
    /\ stream' = [stream EXCEPT ![s] = "free"]
    /\ UNCHANGED <<finiteReq, leases, ctrlReq, w1, w2>>

FiniteArrive ==
    /\ finiteReq = "idle"
    /\ finiteReq' = "waiting"
    /\ UNCHANGED <<stream, leases, ctrlReq, w1, w2>>

FiniteAdmit ==
    /\ finiteReq = "waiting"
    /\ ActiveSlots < MaxSlots
    /\ finiteReq' = "active"
    /\ UNCHANGED <<stream, leases, ctrlReq, w1, w2>>

FiniteComplete ==
    /\ finiteReq = "active"
    /\ finiteReq' = "idle"
    /\ UNCHANGED <<stream, leases, ctrlReq, w1, w2>>

\* --- T-VPD-2: agent lease cap & control-reserve progress ---
LeaseAcquire ==
    /\ AgentUsed < AgentMax
    /\ (EnforceControlReserve => leases < AgentMax - ControlReserve)
    /\ leases' = leases + 1
    /\ UNCHANGED <<stream, finiteReq, ctrlReq, w1, w2>>

LeaseRelease ==
    /\ leases > 0
    /\ leases' = leases - 1
    /\ UNCHANGED <<stream, finiteReq, ctrlReq, w1, w2>>

CtrlArrive ==
    /\ ctrlReq = "idle"
    /\ ctrlReq' = "waiting"
    /\ UNCHANGED <<stream, finiteReq, leases, w1, w2>>

CtrlAdmit ==
    /\ ctrlReq = "waiting"
    /\ AgentUsed < AgentMax
    /\ ctrlReq' = "active"
    /\ UNCHANGED <<stream, finiteReq, leases, w1, w2>>

CtrlComplete ==
    /\ ctrlReq = "active"
    /\ ctrlReq' = "idle"
    /\ UNCHANGED <<stream, finiteReq, leases, w1, w2>>

\* --- T-MEM-2: strict lock-rank order (L_warm < L_mem) vs inverted mutant ---
W1Start ==
    /\ w1 = "idle" /\ ~WarmHeld
    /\ w1' = "hold_warm"
    /\ UNCHANGED <<stream, finiteReq, leases, ctrlReq, w2>>

W1AcquireMem ==
    /\ w1 = "hold_warm" /\ ~MemHeld
    /\ w1' = "hold_both"
    /\ UNCHANGED <<stream, finiteReq, leases, ctrlReq, w2>>

W1Finish ==
    /\ w1 = "hold_both"
    /\ w1' = "idle"
    /\ UNCHANGED <<stream, finiteReq, leases, ctrlReq, w2>>

W2StartOrdered ==
    /\ EnforceLockOrder
    /\ w2 = "idle" /\ ~WarmHeld
    /\ w2' = "hold_warm"
    /\ UNCHANGED <<stream, finiteReq, leases, ctrlReq, w1>>

W2AcquireMemOrdered ==
    /\ EnforceLockOrder
    /\ w2 = "hold_warm" /\ ~MemHeld
    /\ w2' = "hold_both"
    /\ UNCHANGED <<stream, finiteReq, leases, ctrlReq, w1>>

W2StartInverted ==
    /\ ~EnforceLockOrder
    /\ w2 = "idle" /\ ~MemHeld
    /\ w2' = "hold_mem"
    /\ UNCHANGED <<stream, finiteReq, leases, ctrlReq, w1>>

W2AcquireWarmInverted ==
    /\ ~EnforceLockOrder
    /\ w2 = "hold_mem" /\ ~WarmHeld
    /\ w2' = "hold_both"
    /\ UNCHANGED <<stream, finiteReq, leases, ctrlReq, w1>>

W2Finish ==
    /\ w2 = "hold_both"
    /\ w2' = "idle"
    /\ UNCHANGED <<stream, finiteReq, leases, ctrlReq, w1>>

Next ==
    \/ \E s \in Streams: OpenStream(s) \/ StreamDisconnect(s) \/ GraceReclaim(s)
    \/ FiniteArrive \/ FiniteAdmit \/ FiniteComplete
    \/ LeaseAcquire \/ LeaseRelease \/ CtrlArrive \/ CtrlAdmit \/ CtrlComplete
    \/ W1Start \/ W1AcquireMem \/ W1Finish
    \/ W2StartOrdered \/ W2AcquireMemOrdered \/ W2StartInverted \/ W2AcquireWarmInverted \/ W2Finish

Fairness ==
    /\ \A s \in Streams: WF_vars(GraceReclaim(s))
    /\ WF_vars(FiniteAdmit)
    /\ WF_vars(FiniteComplete)
    /\ WF_vars(CtrlAdmit)
    /\ WF_vars(CtrlComplete)
    /\ WF_vars(W1AcquireMem)
    /\ WF_vars(W1Finish)
    /\ WF_vars(W2AcquireMemOrdered)
    /\ WF_vars(W2AcquireWarmInverted)
    /\ WF_vars(W2Finish)

Spec == Init /\ [][Next]_vars /\ Fairness

CapacitySafe ==
    /\ ActiveSlots <= MaxSlots
    /\ (EnforceStreamCap => StreamSlots <= MaxStreams)
    /\ AgentUsed <= AgentMax
    /\ (EnforceControlReserve => leases <= AgentMax - ControlReserve)

StreamReclamation == \A s \in Streams: (stream[s] = "gone") ~> (stream[s] = "free")
FiniteProgress    == (finiteReq = "waiting") ~> (finiteReq = "idle")
ControlProgress   == (ctrlReq = "waiting") ~> (ctrlReq = "idle")
LockProgress      == ((w1 # "idle") ~> (w1 = "idle")) /\ ((w2 # "idle") ~> (w2 = "idle"))
=============================================================================
