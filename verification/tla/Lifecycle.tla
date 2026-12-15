--------------------------- MODULE Lifecycle ---------------------------
EXTENDS Naturals, FiniteSets

\* Two warm slots, one named volume, one protected object per task.
\* Slot IDs and their destination IDs are disjoint. Membership in jail
\* or ledger means the corresponding name has moved to its destination.
CONSTANTS Tasks, Budget, CheckLinks
VARIABLES pc, jail, ledger, lock, attempts, told, attached, links, live, flushed
vars == <<pc, jail, ledger, lock, attempts, told, attached, links, live, flushed>>
NextPC(t, dest) == [pc EXCEPT ![t] = dest]
Booked == {t \in Tasks : pc[t] # "idle"}
Init ==
  /\ pc = [t \in Tasks |-> "idle"]
  /\ jail = {} /\ ledger = {} /\ lock = {}
  /\ attempts = [t \in Tasks |-> 0]
  /\ told = {} /\ attached = {}
  /\ links = {} /\ live = {} /\ flushed = {}

Admit(t) ==
  /\ pc[t] = "idle" /\ lock = {} /\ Cardinality(Booked) < Budget
  /\ pc' = NextPC(t, "slot")
  /\ UNCHANGED <<jail, ledger, lock, attempts, told, attached, links, live, flushed>>

\* The ledger move can fail. Both rollback outcomes are modelled explicitly:
\* (1) commit succeeds -> pc="guest";
\* (2) ledger move fails and jail rollback succeeds -> pc="slot";
\* (3) ledger move fails and jail rollback also fails -> pc="failed" (no guest
\*     starts; slot stays booked until Reap cleans both newJail and slot).
MoveJail(t) ==
  /\ pc[t] = "slot" /\ lock = {}
  /\ lock' = {t} /\ jail' = jail \cup {t} /\ pc' = NextPC(t, "moving")
  /\ UNCHANGED <<ledger, attempts, told, attached, links, live, flushed>>
CommitOrRollback(t) ==
  /\ pc[t] = "moving" /\ lock = {t} /\ lock' = {}
  /\ \/ /\ ledger' = ledger \cup {t} /\ jail' = jail /\ pc' = NextPC(t, "guest")
     \/ /\ ledger' = ledger /\ jail' = jail \ {t} /\ pc' = NextPC(t, "slot")
     \/ /\ ledger' = ledger /\ jail' = jail /\ pc' = NextPC(t, "failed")
  /\ UNCHANGED <<attempts, told, attached, links, live, flushed>>

Configure(t) ==
  /\ pc[t] = "guest" /\ attempts[t] = 0
  /\ attempts' = [attempts EXCEPT ![t] = @ + 1]
  /\ pc' \in {NextPC(t, "ready"), NextPC(t, "failed")}
  /\ UNCHANGED <<jail, ledger, lock, told, attached, links, live, flushed>>

Protect(t) ==
  /\ pc[t] = "ready"
  /\ \/ /\ told' = told \cup {t} /\ pc' = NextPC(t, "written")
     \/ /\ told' = told /\ pc' = NextPC(t, "failed")
  /\ UNCHANGED <<jail, ledger, lock, attempts, attached, links, live, flushed>>
Attach(t) ==
  /\ pc[t] = "written" /\ pc' = NextPC(t, "attached")
  /\ attached' = attached \cup {t}
  /\ UNCHANGED <<jail, ledger, lock, attempts, told, links, live, flushed>>

\* Link and stat are intentionally separate transitions. One permanent
\* link plus one jail link gives the required st_nlink = 2.
Link(t) ==
  /\ pc[t] = "attached" /\ pc' = NextPC(t, "linked")
  /\ links' = links \cup {t}
  /\ UNCHANGED <<jail, ledger, lock, attempts, told, attached, live, flushed>>
Start(t) ==
  /\ pc[t] = "linked"
  /\ IF ~CheckLinks \/ Cardinality(links) = 1
        THEN /\ pc' = NextPC(t, "running") /\ live' = live \cup {t}
        ELSE /\ pc' = NextPC(t, "failed") /\ live' = live
  /\ UNCHANGED <<jail, ledger, lock, attempts, told, attached, links, flushed>>
Flush(t) ==
  /\ pc[t] = "running" /\ pc' = NextPC(t, "synced")
  /\ flushed' = flushed \cup {t}
  /\ UNCHANGED <<jail, ledger, lock, attempts, told, attached, links, live>>
Stop(t) ==
  /\ pc[t] \in {"running", "synced"} /\ live' = live \ {t}
  /\ pc' = NextPC(t, IF pc[t] = "synced" THEN "exit" ELSE "crash")
  /\ UNCHANGED <<jail, ledger, lock, attempts, told, attached, links, flushed>>
Reap(t) ==
  /\ pc[t] \in {"failed", "exit", "crash"} /\ lock = {}
  /\ pc' = NextPC(t, "idle")
  /\ jail' = jail \ {t} /\ ledger' = ledger \ {t}
  /\ attempts' = [attempts EXCEPT ![t] = 0]
  /\ told' = told \ {t} /\ attached' = attached \ {t}
  /\ links' = links \ {t} /\ flushed' = flushed \ {t}
  /\ UNCHANGED <<lock, live>>

Next == \E t \in Tasks :
  Admit(t) \/ MoveJail(t) \/ CommitOrRollback(t) \/ Configure(t) \/ Protect(t)
  \/ Attach(t) \/ Link(t) \/ Start(t) \/ Flush(t) \/ Stop(t) \/ Reap(t)

Accounting == /\ Cardinality(Booked) <= Budget
              /\ \A t \in Tasks : (lock = {} /\ pc[t] # "failed") => ((t \in jail) <=> (t \in ledger))
              /\ live \subseteq (jail \cap ledger) /\ ledger \subseteq Booked
SingleWriter == Cardinality(live) <= 1
Ordering == /\ attached \subseteq told /\ live \subseteq (links \cap attached)
            /\ \A t \in Tasks :
                /\ attempts[t] <= 1
                /\ (t \in live => attempts[t] = 1)
                /\ (pc[t] = "exit" => t \in flushed)
=============================================================================
