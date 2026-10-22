#include <stdlib.h>

typedef struct vilox_text_request vilox_text_request;
vilox_text_request *vilox_text_create(const char *config);
void vilox_text_cancel(vilox_text_request *request);
char *vilox_text_recognize(vilox_text_request *request, const void *png, size_t length);
void vilox_text_destroy(vilox_text_request *request);
