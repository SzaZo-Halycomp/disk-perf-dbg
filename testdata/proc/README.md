# /proc fixtures

Samples for the host and disks parser tests, taken from a Debian 13 host (kernel 6.12).
`diskstats` keeps a partition (`sda1`) and a loop device to test filtering, plus one
hand-written 11-field line (`sdc`, pre-4.18 format, no discard or flush fields).
