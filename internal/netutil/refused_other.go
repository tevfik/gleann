//go:build !windows

package netutil

import "syscall"

var refusedErrnos = []error{syscall.ECONNREFUSED}

// unreachableErrnos are the errnos of "no route to the host" and "the network
// is unreachable".
var unreachableErrnos = []error{syscall.EHOSTUNREACH, syscall.ENETUNREACH}
