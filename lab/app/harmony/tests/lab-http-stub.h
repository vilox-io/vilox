#include <cstdint>
struct Http_Buffer { const char *buffer; uint32_t length; };
struct OH_Http_Interceptor_Headers { char *data; OH_Http_Interceptor_Headers *next; };
struct OH_Http_Interceptor_Request { Http_Buffer url; OH_Http_Interceptor_Headers *headers; };
struct OH_Http_Interceptor_Response { OH_Http_Interceptor_Headers *headers; };
enum OH_Interceptor_Result { OH_CONTINUE, OH_ABORT };
enum OH_Interceptor_Stage { OH_STAGE_REQUEST, OH_STAGE_RESPONSE };
enum OH_Interceptor_Type { OH_TYPE_READ_ONLY };
using OH_Http_InterceptorHandler = OH_Interceptor_Result (*)(OH_Http_Interceptor_Request *, OH_Http_Interceptor_Response *, int32_t *);
struct OH_Http_Interceptor { int32_t groupId; OH_Interceptor_Stage stage; OH_Interceptor_Type type; OH_Http_InterceptorHandler handler; int32_t enabled; };
inline OH_Http_Interceptor *hostObserver = nullptr;
inline bool hostSupported = true;
inline int32_t OH_Http_AddReadOnlyInterceptor(OH_Http_Interceptor *value) {
    if (!hostSupported || hostObserver != nullptr) return 201;
    hostObserver = value; return 0;
}
inline int32_t OH_Http_RemoveInterceptor(OH_Http_Interceptor *value) {
    if (hostObserver != value) return 201;
    hostObserver = nullptr; return 0;
}
