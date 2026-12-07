#!/bin/sh
# Missing index → R3. Fills FBMON_BIG with 3 million rows (once), then runs a
# query on its unindexed column 12 times (two full scans each, > 1 s, so the
# trace logs it).
. "$(dirname "$0")/common.sh"
n=$(echo "SELECT COUNT(*) FROM RDB\$RELATIONS WHERE RDB\$RELATION_NAME = 'FBMON_BIG';" | isql 2>/dev/null | tr -dc '0-9')
if [ "${n:-0}" = "0" ]; then
	log "creating FBMON_BIG (about a minute)"
	isql >/dev/null 2>&1 <<'SQL'
CREATE TABLE FBMON_BIG (ID INTEGER, NOTE VARCHAR(40));
COMMIT;
SET TERM ^;
EXECUTE BLOCK AS DECLARE i INT = 0; BEGIN WHILE (i < 3000000) DO BEGIN INSERT INTO FBMON_BIG VALUES (:i, 'note-' || :i); i = i + 1; END END^
SET TERM ;^
COMMIT;
SQL
	sleep 60 # the long insert may open an incident; let it close
fi
from=$(now_ms)
(for _ in 1 2 3 4 5 6 7 8 9 10 11 12; do
	echo "SELECT COUNT(*) FROM FBMON_BIG WHERE UPPER(NOTE) = 'NOTE-2999999' UNION ALL SELECT COUNT(*) FROM FBMON_BIG WHERE LOWER(NOTE) = 'note-1999999';"
	sleep 8
done) | isql >/dev/null 2>&1
to=$(now_ms)
sleep 30
report noindex $((from - 30000)) $((to + 30000)) R3
