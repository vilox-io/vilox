#ifndef VILOX_VPN_BRIDGE_H
#define VILOX_VPN_BRIDGE_H
#include <stdint.h>
#include <stddef.h>
int vilox_protect(uintptr_t token, int fd);
int vilox_event(uintptr_t token, const char *json);
int vilox_resolve_dns(uintptr_t token, const void *query, size_t query_length, void **answer, size_t *answer_length, char **error);
char *vilox_cancel_dns(uintptr_t token);
#endif
