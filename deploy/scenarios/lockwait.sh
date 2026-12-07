#!/bin/sh
# Lock wait → R2. One client updates a row and holds it for 60 s; a second
# client updates the same row and waits (then fails on the update conflict).
. "$(dirname "$0")/common.sh"
isql >/dev/null 2>&1 <<'SQL' || true
RECREATE TABLE FBMON_LOCKT (ID INTEGER PRIMARY KEY, QTY INTEGER);
COMMIT;
INSERT INTO FBMON_LOCKT VALUES (1, 0);
COMMIT;
SQL
from=$(now_ms)
(echo "UPDATE FBMON_LOCKT SET QTY = QTY + 1 WHERE ID = 1;"; sleep 60; echo "COMMIT;") | isql >/dev/null 2>&1 &
sleep 3
echo "UPDATE FBMON_LOCKT SET QTY = QTY + 2 WHERE ID = 1; COMMIT;" | isql >/dev/null 2>&1 || true
wait
sleep 40
report lockwait $((from - 30000)) "$(now_ms)" R2
