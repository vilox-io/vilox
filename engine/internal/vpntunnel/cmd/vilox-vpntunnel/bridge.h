#ifndef VILOX_VPN_BRIDGE_H
#define VILOX_VPN_BRIDGE_H
#include <stdint.h>
int vilox_protect(uintptr_t token, int fd);
int vilox_event(uintptr_t token, const char *json);
#endif
