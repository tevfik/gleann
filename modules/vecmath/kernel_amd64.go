package vecmath

import "golang.org/x/sys/cpu"

// haveSIMD: every x86 processor with AVX2 sold since 2013 has the other two as
// well, but a virtual machine may hide them.
var haveSIMD = cpu.X86.HasAVX2 && cpu.X86.HasFMA && cpu.X86.HasF16C
