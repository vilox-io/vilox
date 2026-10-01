package main

// Linux x86_64 ABI; checked against Go1.27.1's bundled x/sys zsysnum_linux_amd64.go.
// syscall's frozen amd64 constant table does not expose renameat2.
const renameat2Trap = 316
