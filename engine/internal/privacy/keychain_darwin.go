//go:build darwin && cgo

package privacy

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>
#include <stdlib.h>
#include <string.h>
static OSStatus vilox_set(const char *name, const void *bytes, size_t len) {
 CFStringRef account=CFStringCreateWithCString(NULL,name,kCFStringEncodingUTF8);
 const void *keys[]={kSecClass,kSecAttrService,kSecAttrAccount};
 const void *vals[]={kSecClassGenericPassword,CFSTR("dev.vilox.studio"),account};
 CFDictionaryRef query=CFDictionaryCreate(NULL,keys,vals,3,&kCFTypeDictionaryKeyCallBacks,&kCFTypeDictionaryValueCallBacks);
 CFDataRef data=CFDataCreate(NULL,bytes,len);
 const void *ukeys[]={kSecValueData};const void *uvals[]={data};
 CFDictionaryRef update=CFDictionaryCreate(NULL,ukeys,uvals,1,&kCFTypeDictionaryKeyCallBacks,&kCFTypeDictionaryValueCallBacks);
 OSStatus status=SecItemUpdate(query,update);
 if(status==errSecItemNotFound){CFMutableDictionaryRef add=CFDictionaryCreateMutableCopy(NULL,0,query);CFDictionarySetValue(add,kSecValueData,data);CFDictionarySetValue(add,kSecAttrAccessible,kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly);status=SecItemAdd(add,NULL);CFRelease(add);}
 CFRelease(update);CFRelease(data);CFRelease(query);CFRelease(account);return status;
}
static OSStatus vilox_get(const char *name, void **out, size_t *len) {
 CFStringRef account=CFStringCreateWithCString(NULL,name,kCFStringEncodingUTF8);
 const void *keys[]={kSecClass,kSecAttrService,kSecAttrAccount,kSecReturnData,kSecMatchLimit};
 const void *vals[]={kSecClassGenericPassword,CFSTR("dev.vilox.studio"),account,kCFBooleanTrue,kSecMatchLimitOne};
 CFDictionaryRef query=CFDictionaryCreate(NULL,keys,vals,5,&kCFTypeDictionaryKeyCallBacks,&kCFTypeDictionaryValueCallBacks);
 CFTypeRef result=NULL;OSStatus status=SecItemCopyMatching(query,&result);
 if(status==errSecSuccess){*len=CFDataGetLength(result);*out=malloc(*len);if(!*out){status=errSecAllocate;}else{memcpy(*out,CFDataGetBytePtr(result),*len);}CFRelease(result);}
 CFRelease(query);CFRelease(account);return status;
}
static OSStatus vilox_delete(const char *name) {
 CFStringRef account=CFStringCreateWithCString(NULL,name,kCFStringEncodingUTF8);
 const void *keys[]={kSecClass,kSecAttrService,kSecAttrAccount};
 const void *vals[]={kSecClassGenericPassword,CFSTR("dev.vilox.studio"),account};
 CFDictionaryRef query=CFDictionaryCreate(NULL,keys,vals,3,&kCFTypeDictionaryKeyCallBacks,&kCFTypeDictionaryValueCallBacks);
 OSStatus status=SecItemDelete(query);CFRelease(query);CFRelease(account);return status;
}
*/
import "C"
import (
	"fmt"
	"unsafe"
)

type Keychain struct{}

func (Keychain) Get(name string) ([]byte, error) {
	n := C.CString(name)
	defer C.free(unsafe.Pointer(n))
	var p unsafe.Pointer
	var count C.size_t
	s := C.vilox_get(n, &p, &count)
	if s == -25300 {
		return nil, ErrKeyNotFound
	}
	if s != 0 {
		return nil, fmt.Errorf("Keychain read unavailable (OSStatus %d)", s)
	}
	defer C.free(p)
	return C.GoBytes(p, C.int(count)), nil
}
func (Keychain) Set(name string, b []byte) error {
	if len(b) == 0 {
		return fmt.Errorf("empty Keychain value")
	}
	n := C.CString(name)
	defer C.free(unsafe.Pointer(n))
	s := C.vilox_set(n, unsafe.Pointer(&b[0]), C.size_t(len(b)))
	if s != 0 {
		return fmt.Errorf("Keychain write unavailable (OSStatus %d)", s)
	}
	return nil
}

func (Keychain) Delete(name string) error {
	n := C.CString(name)
	defer C.free(unsafe.Pointer(n))
	status := C.vilox_delete(n)
	if status != 0 && status != -25300 {
		return fmt.Errorf("Keychain deletion unavailable (OSStatus %d)", status)
	}
	return nil
}
