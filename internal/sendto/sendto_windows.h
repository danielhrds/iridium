#pragma once
#include <stddef.h>

#ifdef __cplusplus
extern "C" {
#endif
long sendto_folder(wchar_t **path, size_t *length);
void sendto_free(wchar_t *path);
long sendto_write(const wchar_t *path, const wchar_t *exe, const wchar_t *args);
long sendto_remove(const wchar_t *path, const wchar_t *args);
#ifdef __cplusplus
}
#endif
