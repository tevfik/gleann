//go:build cgo && eif

// Binaries built on glibc 2.38+ would need the __isoc23_* symbols, which older
// systems do not have, so they are defined here on top of the classic ones.
//
// The classic functions are reached through assembler names: on glibc 2.38+
// <stdlib.h> redirects a plain strtoul() to __isoc23_strtoul(), and the wrapper
// would call itself forever. libgomp parses OMP_NUM_THREADS with it before
// main, so the whole program hung at startup.
#if defined(__linux__)
long gleann_strtol(const char *, char **, int) __asm__("strtol");
unsigned long gleann_strtoul(const char *, char **, int) __asm__("strtoul");
long long gleann_strtoll(const char *, char **, int) __asm__("strtoll");
unsigned long long gleann_strtoull(const char *, char **, int) __asm__("strtoull");

long __isoc23_strtol(const char *nptr, char **endptr, int base) { return gleann_strtol(nptr, endptr, base); }
unsigned long __isoc23_strtoul(const char *nptr, char **endptr, int base) { return gleann_strtoul(nptr, endptr, base); }
long long __isoc23_strtoll(const char *nptr, char **endptr, int base) { return gleann_strtoll(nptr, endptr, base); }
unsigned long long __isoc23_strtoull(const char *nptr, char **endptr, int base) { return gleann_strtoull(nptr, endptr, base); }
#endif
