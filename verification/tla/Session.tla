----------------------------- MODULE Session -----------------------------
\* One representative exec port, serialized Delete and allocation. The
\* guest can learn of the exec even when the start reply is lost.
CONSTANT RequireRelease, KeepAmbiguous
VARIABLES port, guest, knows, drive, mayHaveRun
vars == <<port, guest, knows, drive, mayHaveRun>>
Init == /\ port = "free" /\ guest = FALSE /\ knows = FALSE
        /\ drive = "fresh" /\ mayHaveRun = FALSE

Allocate == /\ port = "free" /\ port' = "allocated"
            /\ UNCHANGED <<guest, knows>>
Open == /\ port = "allocated" /\ port' = "opened" /\ knows' = TRUE
        /\ guest' \in BOOLEAN
Delete == /\ port \in {"allocated", "opened"}
          /\ port' = "deleted" /\ UNCHANGED <<knows, guest>>
Return == /\ port = "deleted"
          /\ \/ /\ knows = FALSE \/ ~RequireRelease
                /\ port' = "free" /\ guest' = guest
             \/ /\ knows /\ port' = "free" /\ guest' = FALSE  \* RELEASE OK
             \/ /\ knows /\ port' = "retired" /\ guest' = guest
          /\ knows' = FALSE

\* Only the first Start of a newly built drive may discard it. Launch
\* and optional Docker relay setup both precede sending a guest config.
Start == /\ drive = "fresh"
         /\ \/ /\ drive' = "discarded" /\ mayHaveRun' = FALSE  \* setup failure
            \/ /\ drive' = "opening" /\ mayHaveRun' = FALSE
SessionResult ==
    /\ drive = "opening"
    /\ \/ /\ drive' = "discarded" /\ mayHaveRun' = FALSE  \* ErrBeforeExec
       \/ /\ drive' = "retained" /\ mayHaveRun' = TRUE   \* successful start
       \/ /\ drive' = IF KeepAmbiguous THEN "retained" ELSE "discarded"
          /\ mayHaveRun' \in BOOLEAN                \* ambiguous transport error
Next == \/ /\ Allocate \/ Open \/ Delete \/ Return
           /\ UNCHANGED <<drive, mayHaveRun>>
        \/ /\ Start \/ SessionResult
           /\ UNCHANGED <<port, guest, knows>>
        \/ /\ port = "retired" /\ drive \in {"retained", "discarded"}
           /\ UNCHANGED vars
NoAlias == port \in {"free", "allocated"} => guest = FALSE
Preserve == mayHaveRun => drive = "retained"
=============================================================================
