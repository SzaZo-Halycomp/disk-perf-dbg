#!/bin/sh
# Long transaction → R7. A client keeps a snapshot transaction open for
# 11.5 minutes while load runs, so the gap (Next − OAT) grows.
. "$(dirname "$0")/common.sh"
from=$(now_ms)
(echo "SET TRANSACTION SNAPSHOT; SELECT COUNT(*) FROM RDB\$DATABASE;"; sleep 690; echo "COMMIT;") | isql >/dev/null 2>&1 &
load 690
wait
report longtx "$from" "$(now_ms)" R7
