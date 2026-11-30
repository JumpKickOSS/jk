/* WASI has no netdb.h. libpg_query's headers include it for two sizes only (walreceiver.h). */
#ifndef JK_COMPAT_NETDB_H
#define JK_COMPAT_NETDB_H
#define NI_MAXHOST 1025
#define NI_MAXSERV 32
#endif
