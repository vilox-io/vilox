//go:build darwin && cgo

// Package inspectorhelper owns one native Apple service in a disposable process.
package inspectorhelper

/*
#cgo CFLAGS: -fblocks
#cgo LDFLAGS: -framework CoreFoundation -lobjc
#include <CoreFoundation/CoreFoundation.h>
#include <dispatch/dispatch.h>
#include <dlfcn.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <uuid/uuid.h>
#include <xpc/xpc.h>

extern void *objc_retain(void *);
extern void objc_release(void *);
typedef void *ref;
typedef struct { ref device; ref service; int connected; int session; } inspector_owner;
typedef struct { ref *items; size_t count; int failed; } inspector_peers;
static void (*browse)(uint32_t, dispatch_queue_t, void (^)(ref, bool));
static const char *(*peer_name)(ref);
static void (*peer_uuid)(ref, uuid_t);
static xpc_object_t (*peer_properties)(ref);
static int (*peer_type)(ref);
static ref (*create_device)(ref, int32_t *, CFErrorRef *);
static CFStringRef (*device_udid)(ref);
static int32_t (*connect_device)(ref);
static int32_t (*start_session)(ref);
static int32_t (*stop_session)(ref);
static int32_t (*disconnect_device)(ref);
static int32_t (*start_service)(ref, CFStringRef, CFDictionaryRef, ref *);
static int (*service_socket)(ref);
static ref (*service_tls)(ref);
static void (*invalidate_service)(ref);

static int load_inspector(void) {
 void *rsd=dlopen("/System/Library/PrivateFrameworks/RemoteServiceDiscovery.framework/RemoteServiceDiscovery",RTLD_NOW|RTLD_LOCAL);
 void *md=dlopen("/Library/Apple/System/Library/PrivateFrameworks/MobileDevice.framework/MobileDevice",RTLD_NOW|RTLD_LOCAL);
 if(!rsd || !md) return 0;
#define LOAD(handle,target,symbol) target=dlsym(handle,symbol); if(!target) return 0
 LOAD(rsd,browse,"remote_device_browse_present");
 LOAD(rsd,peer_name,"remote_device_get_name");
 LOAD(rsd,peer_uuid,"remote_device_copy_uuid");
 LOAD(rsd,peer_properties,"remote_device_copy_properties");
 LOAD(rsd,peer_type,"remote_device_get_type");
 LOAD(md,create_device,"AMDeviceCreateWithRemoteDeviceWithError");
 LOAD(md,device_udid,"AMDeviceCopyDeviceIdentifier");
 LOAD(md,connect_device,"AMDeviceConnect");
 LOAD(md,start_session,"AMDeviceStartSession");
 LOAD(md,stop_session,"AMDeviceStopSession");
 LOAD(md,disconnect_device,"AMDeviceDisconnect");
 LOAD(md,start_service,"AMDeviceSecureStartService");
 LOAD(md,service_socket,"AMDServiceConnectionGetSocket");
 LOAD(md,service_tls,"AMDServiceConnectionGetSecureIOContext");
 LOAD(md,invalidate_service,"AMDServiceConnectionInvalidate");
#undef LOAD
 return 1;
}

static int32_t close_inspector(inspector_owner *owner) {
 int32_t result=0;
 if(owner->service) { invalidate_service(owner->service); CFRelease(owner->service); }
 if(owner->session) result=stop_session(owner->device);
 if(owner->connected) { int32_t error=disconnect_device(owner->device); if(!result) result=error; }
 if(owner->device) CFRelease(owner->device);
 memset(owner,0,sizeof(*owner));
 return result;
}

// The RSD present-browser callback is (device, enumerationComplete). The final
// callback has no device. Retain the actual objects, then inspect them outside
// the callback queue; synchronous MobileDevice APIs must not block that queue.
static int open_inspector(const char *udid, inspector_owner *owner, int *fd, int32_t *platform_error) {
 if(!load_inspector()) return 1;
 dispatch_queue_t queue=dispatch_queue_create("dev.vilox.webinspector.discovery",DISPATCH_QUEUE_SERIAL);
 dispatch_semaphore_t complete=dispatch_semaphore_create(0);
 __block inspector_peers peers={0};
 // The browse argument is a mask; zero requests the native all-types mask.
 browse(0,queue,^(ref device,bool finished) {
  if(device) {
   ref *items=realloc(peers.items,(peers.count+1)*sizeof(ref));
   if(items) { peers.items=items; peers.items[peers.count++]=objc_retain(device); }
   else peers.failed=1;
  }
  if(finished) dispatch_semaphore_signal(complete);
 });
 dispatch_semaphore_wait(complete,DISPATCH_TIME_FOREVER);
 // browse_present is void and owns its one-shot browser internally. Unlike
 // start_browsing, it does not hand the caller a cancelable browser reference.
 dispatch_sync(queue,^{});
 dispatch_release(complete);
 dispatch_release(queue);
 if(peers.failed) {
  for(size_t i=0;i<peers.count;i++) objc_release(peers.items[i]);
  free(peers.items);
  return 2;
 }
 int result=3;
 ref selected=NULL;
 for(size_t i=0;i<peers.count;i++) {
  ref peer=peers.items[i];
  // Inspect the returned carrier type, not the browse mask.
  if(peer_type(peer)!=10) continue;
  xpc_object_t properties=peer_properties(peer);
  const char *identifier=properties && xpc_get_type(properties)==XPC_TYPE_DICTIONARY ? xpc_dictionary_get_string(properties,"UniqueDeviceID") : NULL;
  int exact=identifier && strcmp(identifier,udid)==0;
  if(properties) xpc_release(properties);
  if(!exact) continue;
  // Creating from this retained peer awaits its native connected callback.
  // UUID-only lookups are ambiguous: NCM and CoreDevice may share a UUID.
  int32_t error=0; CFErrorRef detail=NULL;
  ref device=create_device(peer,&error,&detail);
  if(detail) CFRelease(detail);
  if(!device) { *platform_error=error; result=5; break; }
  CFStringRef actual=device_udid(device);
  CFStringRef expected=CFStringCreateWithCString(NULL,udid,kCFStringEncodingUTF8);
  int same=actual && expected && CFEqual(actual,expected);
  if(actual) CFRelease(actual);
  if(expected) CFRelease(expected);
  const char *name=peer_name(peer); uuid_t uuid={0}; peer_uuid(peer,uuid);
  if(!same || !name || !*name || uuid_is_null(uuid)) { CFRelease(device); result=5; break; }
  if(selected) { CFRelease(device); result=4; break; }
  selected=peer;
  owner->device=device;
  result=0;
 }
 for(size_t i=0;i<peers.count;i++) objc_release(peers.items[i]);
 free(peers.items);
 if(result) { close_inspector(owner); return result; }
 *platform_error=connect_device(owner->device);
 if(*platform_error) { close_inspector(owner); return 6; }
 owner->connected=1;
 *platform_error=start_session(owner->device);
 if(*platform_error) { close_inspector(owner); return 7; }
 owner->session=1;
 // A present peer may have an empty services cache. The authorized native
 // service-open receipt proves availability; a failed open is terminal.
 *platform_error=start_service(owner->device,CFSTR("com.apple.webinspector"),NULL,&owner->service);
 if(*platform_error || !owner->service) { close_inspector(owner); return 8; }
 *fd=service_socket(owner->service);
 if(*fd<0 || service_tls(owner->service)) { close_inspector(owner); return 9; }
 return 0;
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"unsafe"
)

// Run is called only by the owned helper command, never by the Engine process.
// Its synchronous NSXPC calls are contained by the parent's process lifetime.
func Run(ctx context.Context, udid string) (result error) {
	value := C.CString(udid)
	defer C.free(unsafe.Pointer(value))
	var owner C.inspector_owner
	var fd C.int
	var platform C.int32_t
	stage := C.open_inspector(value, &owner, &fd, &platform)
	if stage != 0 {
		return fmt.Errorf("IOS_WEBINSPECTOR_NATIVE_OPEN_FAILED_%d:0x%08x", int(stage), uint32(platform))
	}
	defer func() {
		if code := C.close_inspector(&owner); code != 0 {
			result = errors.Join(result, fmt.Errorf("IOS_WEBINSPECTOR_NATIVE_CLOSE_FAILED:0x%08x", uint32(code)))
		}
	}()
	duplicate, err := syscall.Dup(int(fd))
	if err != nil {
		return errors.New("IOS_WEBINSPECTOR_NATIVE_SOCKET_DUP_FAILED")
	}
	file := os.NewFile(uintptr(duplicate), "webinspector")
	connection, err := net.FileConn(file)
	file.Close()
	if err != nil {
		return errors.New("IOS_WEBINSPECTOR_NATIVE_SOCKET_ADOPTION_FAILED")
	}
	defer connection.Close()
	if err = ctx.Err(); err != nil {
		return errors.New("IOS_WEBINSPECTOR_NATIVE_CANCELED")
	}
	// stdout contains only the original WebKit stream. Readiness is a fixed,
	// bounded control record on stderr, before either forwarding pump starts.
	if _, err = fmt.Fprintln(os.Stderr, "IOS_WEBINSPECTOR_NATIVE_READY"); err != nil {
		return errors.New("IOS_WEBINSPECTOR_NATIVE_CONTROL_CLOSED")
	}
	done := make(chan error, 2)
	go func() { _, e := io.Copy(connection, os.Stdin); done <- e }()
	go func() { _, e := io.Copy(os.Stdout, connection); done <- e }()
	completed := 0
	select {
	case err = <-done:
		completed++
	case <-ctx.Done():
		err = ctx.Err()
	}
	connection.Close()
	os.Stdin.Close()
	os.Stdout.Close()
	// Closing both sides releases both pumps before native session teardown.
	for completed < 2 {
		<-done
		completed++
	}
	if ctx.Err() != nil {
		return errors.New("IOS_WEBINSPECTOR_NATIVE_CANCELED")
	}
	if err != nil {
		return errors.New("IOS_WEBINSPECTOR_NATIVE_TRANSPORT_FAILED")
	}
	return nil
}
