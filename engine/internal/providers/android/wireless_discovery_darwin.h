#ifndef VILOX_ANDROID_WIRELESS_DISCOVERY_H
#define VILOX_ANDROID_WIRELESS_DISCOVERY_H

#include <stdint.h>

typedef struct vilox_bonjour vilox_bonjour;
typedef struct {
    char name[256];
    char address[46];
    uint32_t interface_index;
    uint32_t scope_id;
    uint16_t port;
    int kind;
} vilox_bonjour_candidate;

vilox_bonjour *vilox_bonjour_open(void);
int vilox_bonjour_error(vilox_bonjour *state);
int vilox_bonjour_fd(vilox_bonjour *state);
int vilox_bonjour_process(vilox_bonjour *state);
int vilox_bonjour_candidate_at(vilox_bonjour *state, int index, vilox_bonjour_candidate *candidate);
void vilox_bonjour_close(vilox_bonjour *state);

#endif
