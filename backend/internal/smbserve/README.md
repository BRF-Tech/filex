# internal/smbserve

A trimmed and changed copy of [tobychui/smbsrv](https://github.com/tobychui/smbsrv),
taken from commit `985f4a1e473584a87320336c2ddde782f796d4b9`. The licence is MIT and
is in [LICENSE](LICENSE), with the copyright notice of the original.

It is a copy and not a module dependency on purpose: this code reads what any
program on the computer sends it, so it changes only when somebody has read the
change.

## What was left out

SMB1, SMB 2.x and 3.0.x, guest and anonymous
logins, unsigned sessions, HMAC-SHA256 signing, encryption, several users,
permissions by path, the share on the local disk, durable handles, write and handle
caching, oplocks, server-side copy, snapshots, the Apple extensions, extended
attributes, object ids, directory polling, the LSA and DsRole pipes, WS-Discovery,
the command and the examples.

## What was changed

- It listens on 127.0.0.1 and ::1 only, on one port for both.
- SMB 3.1.1 with SHA-512 and a common signing algorithm (AES-GMAC or AES-CMAC), or no
  connection.
- SMB1 is not spoken. Its NEGOTIATE is answered only to say "ask again in SMB2":
  Windows opens a connection to another port than 445 that way.
- One account for one run, made up by the caller.
- One server has several shares, which can come and go.
- Requests that take long are answered with STATUS_PENDING, CLOSE inside a compound
  included: closing a file uploads it.
- A file that is deleted with its last handle is deleted before it is closed.
- Named streams live in memory while their file is open.
- Limits on connections, logins, sessions, shares, open files, locks, waiting
  requests, frames and streams; a panic ends its connection and nothing else.
- The log never has a file's or an account's name.

## Defects of the original that were fixed

Each has a test.

| What | Test |
|---|---|
| U+F029 twice was `..` after the check for it, so a path could leave the share | `TestNamesDoNotLeaveTheFolder`, `FuzzNames` |
| An RPC bind with a fragment size of 24 to 31 bytes never ended | `TestATinyFragmentSizeIsRefusedOrRaised` |
| An offset from 2^63 on was negative for the file | `TestImpossibleOffsetsAreRefused` |
| A panic in one request ended the process | `TestAPanicEndsTheConnectionOnly` |
| No limits before the login | `TestStrangersDoNotKeepTheClientOut`, `TestFramesAreBounded` |
| Wildcards took exponential time | `TestAPatternOfStarsIsQuick`, `FuzzPattern` |
| A file opened while its session ended was never closed | `TestAFileOpenedForAGoneSessionIsClosed` |
| A waiting lock came through for a closed handle | `TestALockThatWaitsEndsWithItsFile`, `TestAClosedHandleGetsNoLock` |
| A length near the end of the number range passed the check | `TestAReaderRefusesLengthsThatOverflow` |
| A signing algorithm the client had not offered was picked | `TestSigningMustBeCommon` |
| Windows was allowed to keep files offline | `TestWindowsMustNotKeepFilesOffline` |
| File and account names were in the log | `TestTheLogNamesNobody` |
| A long CLOSE at the end of a compound had no interim answer | `TestALongCloseIsAnsweredAtOnce` |
