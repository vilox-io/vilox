//go:build darwin && cgo

#include "wireless_discovery_darwin.h"
#include <arpa/inet.h>
#include <dns_sd.h>
#include <stdlib.h>
#include <string.h>

#define VILOX_BONJOUR_LIMIT 1024

typedef struct {
    struct vilox_bonjour *owner;
    DNSServiceRef resolve;
    DNSServiceRef addresses;
    char name[256];
    char type[32];
    char domain[1009];
    char host[1009];
    uint32_t interface_index;
    uint32_t resolved_interface_index;
    uint16_t port;
    int kind;
    int live;
} vilox_bonjour_service;

typedef struct {
    vilox_bonjour_service *service;
    char address[46];
    uint32_t interface_index;
    uint32_t scope_id;
} vilox_bonjour_address;

struct vilox_bonjour {
    DNSServiceRef shared;
    vilox_bonjour_service services[VILOX_BONJOUR_LIMIT];
    vilox_bonjour_address addresses[VILOX_BONJOUR_LIMIT];
    int service_count;
    int error;
};

static void record_error(vilox_bonjour *state, DNSServiceErrorType error) {
    // A negative A/AAAA answer supplies no address; it must not discard a
    // positive answer for the other family. Error callback data is undefined.
    if (error != kDNSServiceErr_NoSuchRecord && !state->error) state->error = error;
}

static void clear_addresses(vilox_bonjour_service *service) {
    for (int i = 0; i < VILOX_BONJOUR_LIMIT; i++) {
        if (service->owner->addresses[i].service == service) service->owner->addresses[i].service = NULL;
    }
}

static void address_reply(DNSServiceRef ref, DNSServiceFlags flags, uint32_t interface_index,
    DNSServiceErrorType error, const char *hostname, const struct sockaddr *address, uint32_t ttl, void *context) {
    (void)ref; (void)hostname; (void)ttl;
    vilox_bonjour_service *service = context;
    vilox_bonjour *state = service->owner;
    if (error) { record_error(state, error); return; }
    if (!service->live) return;
    char text[46];
    uint32_t scope_id = 0;
    const void *bytes;
    if (address->sa_family == AF_INET) {
        bytes = &((const struct sockaddr_in *)address)->sin_addr;
    } else if (address->sa_family == AF_INET6) {
        const struct sockaddr_in6 *ipv6 = (const struct sockaddr_in6 *)address;
        bytes = &ipv6->sin6_addr;
        scope_id = ipv6->sin6_scope_id;
    } else {
        state->error = kDNSServiceErr_BadParam; return;
    }
    if (!inet_ntop(address->sa_family, bytes, text, sizeof(text))) {
        state->error = kDNSServiceErr_BadParam; return;
    }
    int empty = -1;
    for (int i = 0; i < VILOX_BONJOUR_LIMIT; i++) {
        vilox_bonjour_address *entry = &state->addresses[i];
        if (!entry->service) { if (empty < 0) empty = i; continue; }
        if (entry->service == service && entry->interface_index == interface_index &&
            entry->scope_id == scope_id && strcmp(entry->address, text) == 0) {
            if (!(flags & kDNSServiceFlagsAdd)) entry->service = NULL;
            return;
        }
    }
    if (!(flags & kDNSServiceFlagsAdd)) return;
    if (empty < 0) { state->error = kDNSServiceErr_NoMemory; return; }
    state->addresses[empty] = (vilox_bonjour_address){.service = service,
        .interface_index = interface_index, .scope_id = scope_id};
    strcpy(state->addresses[empty].address, text);
}

static void resolve_reply(DNSServiceRef ref, DNSServiceFlags flags, uint32_t interface_index,
    DNSServiceErrorType error, const char *fullname, const char *host, uint16_t port,
    uint16_t txt_length, const unsigned char *txt, void *context) {
    (void)ref; (void)fullname; (void)txt_length; (void)txt;
    vilox_bonjour_service *service = context;
    vilox_bonjour *state = service->owner;
    if (error) { record_error(state, error); return; }
    (void)flags;
    if (!service->live) return;
    if (!port || !host || strlen(host) >= sizeof(service->host)) {
        state->error = kDNSServiceErr_BadParam; return;
    }
    if (service->addresses && service->port == ntohs(port) && service->resolved_interface_index == interface_index &&
        strcmp(service->host, host) == 0) return;
    if (service->addresses) DNSServiceRefDeallocate(service->addresses);
    service->addresses = NULL;
    clear_addresses(service);
    strcpy(service->host, host);
    service->port = ntohs(port);
    service->resolved_interface_index = interface_index;
    DNSServiceRef addresses = state->shared;
    error = DNSServiceGetAddrInfo(&addresses, kDNSServiceFlagsShareConnection, interface_index,
        kDNSServiceProtocol_IPv4 | kDNSServiceProtocol_IPv6, host, address_reply, service);
    if (error) record_error(state, error);
    else service->addresses = addresses;
}

static void browse_reply(DNSServiceRef ref, DNSServiceFlags flags, uint32_t interface_index,
    DNSServiceErrorType error, const char *name, const char *type, const char *domain, void *context) {
    (void)ref;
    vilox_bonjour *state = context;
    if (error) { record_error(state, error); return; }
    // MoreComing groups immediately queued callbacks; it never means the
    // continuous browse is complete. Mutate the set and publish only once at
    // the host's snapshot boundary, including when an operation was cancelled.
    if (!name || !type || !domain || !*name || strlen(name) >= 256 || strlen(type) >= 32 || strlen(domain) >= 1009) {
        state->error = kDNSServiceErr_BadParam; return;
    }
    char normalized_type[32];
    strcpy(normalized_type, type);
    size_t type_length = strlen(normalized_type);
    if (type_length && normalized_type[type_length - 1] == '.') normalized_type[type_length - 1] = 0;
    int kind;
    if (strcmp(normalized_type, "_adb-tls-pairing._tcp") == 0) kind = 0;
    else if (strcmp(normalized_type, "_adb-tls-connect._tcp") == 0) kind = 1;
    else if (strcmp(normalized_type, "_adb._tcp") == 0) kind = 2;
    else { state->error = kDNSServiceErr_BadParam; return; }
    vilox_bonjour_service *service = NULL;
    for (int i = 0; i < state->service_count; i++) {
        vilox_bonjour_service *entry = &state->services[i];
        if (entry->interface_index == interface_index && strcmp(entry->name, name) == 0 &&
            strcmp(entry->type, type) == 0 && strcmp(entry->domain, domain) == 0) {
            service = entry; break;
        }
    }
    if (!(flags & kDNSServiceFlagsAdd)) {
        if (service) {
            service->live = 0;
            if (service->addresses) DNSServiceRefDeallocate(service->addresses);
            if (service->resolve) DNSServiceRefDeallocate(service->resolve);
            service->addresses = service->resolve = NULL;
            clear_addresses(service);
        }
        return;
    }
    if (service && service->live) return;
    if (!service) {
        if (state->service_count == VILOX_BONJOUR_LIMIT) { state->error = kDNSServiceErr_NoMemory; return; }
        service = &state->services[state->service_count++];
        service->owner = state;
        service->interface_index = interface_index;
        service->kind = kind;
        strcpy(service->name, name); strcpy(service->type, type); strcpy(service->domain, domain);
    }
    service->live = 1;
    DNSServiceRef resolve = state->shared;
    error = DNSServiceResolve(&resolve, kDNSServiceFlagsShareConnection, interface_index,
        name, type, domain, resolve_reply, service);
    if (error) record_error(state, error);
    else service->resolve = resolve;
}

vilox_bonjour *vilox_bonjour_open(void) {
    vilox_bonjour *state = calloc(1, sizeof(*state));
    if (!state) return NULL;
    state->error = DNSServiceCreateConnection(&state->shared);
    if (state->error) return state;
    const char *types[] = {"_adb-tls-pairing._tcp", "_adb-tls-connect._tcp", "_adb._tcp"};
    for (int i = 0; i < 3; i++) {
        DNSServiceRef browse = state->shared;
        state->error = DNSServiceBrowse(&browse, kDNSServiceFlagsShareConnection, 0, types[i], NULL, browse_reply, state);
        if (state->error) break;
    }
    return state;
}

int vilox_bonjour_error(vilox_bonjour *state) { return state->error; }
int vilox_bonjour_fd(vilox_bonjour *state) { return DNSServiceRefSockFD(state->shared); }
int vilox_bonjour_process(vilox_bonjour *state) {
    DNSServiceErrorType error = DNSServiceProcessResult(state->shared);
    if (error) record_error(state, error);
    return state->error;
}

int vilox_bonjour_candidate_at(vilox_bonjour *state, int index, vilox_bonjour_candidate *candidate) {
    if (index < 0 || index >= VILOX_BONJOUR_LIMIT) return 0;
    vilox_bonjour_address *address = &state->addresses[index];
    if (!address->service || !address->service->live) return 0;
    vilox_bonjour_service *service = address->service;
    strcpy(candidate->name, service->name); strcpy(candidate->address, address->address);
    candidate->interface_index = address->interface_index;
    candidate->scope_id = address->scope_id;
    candidate->port = service->port;
    candidate->kind = service->kind;
    return 1;
}

void vilox_bonjour_close(vilox_bonjour *state) {
    // Deallocating the shared parent cancels/frees every remaining child ref.
    if (state->shared) DNSServiceRefDeallocate(state->shared);
    free(state);
}
