--------------------------- MODULE Ownership ---------------------------
EXTENDS FiniteSets
\* T-AZ-3. One volume, two runtime classes. Store reads are complete and
\* successful. Create and start each linearize with their policy decision.
CONSTANT EnforceCreate
VARIABLES stored, running, owned
vars == <<stored, running, owned>>
Classes == {"vesper", "other"}
Init == /\ stored = {} /\ running = {} /\ owned = FALSE

Create(c) ==
  /\ c \notin stored
  /\ ~EnforceCreate \/
     IF c = "vesper" THEN owned \/ "other" \notin stored
     ELSE ~owned /\ "vesper" \notin stored
  /\ stored' = stored \cup {c}
  /\ UNCHANGED <<running, owned>>
Start(c) ==
  /\ c \in stored \ running
  /\ IF c = "vesper" THEN owned \/ "other" \notin stored ELSE ~owned
  /\ running' = running \cup {c}
  /\ owned' = (owned \/ c = "vesper")
  /\ UNCHANGED stored
Stop(c) ==
  /\ c \in running /\ running' = running \ {c}
  /\ UNCHANGED <<stored, owned>>
Remove(c) ==
  /\ c \in stored \ running /\ stored' = stored \ {c}
  /\ UNCHANGED <<running, owned>>
DeleteVolume == /\ stored = {} /\ owned /\ owned' = FALSE
                /\ UNCHANGED <<stored, running>>
Next == DeleteVolume \/ (\E c \in Classes : Create(c) \/ Start(c) \/ Stop(c) \/ Remove(c))
Disjoint == /\ running \subseteq stored
            /\ ("vesper" \in running => owned)
            /\ (owned => "other" \notin running)
            /\ ~("vesper" \in stored /\ "other" \in stored)
=============================================================================
