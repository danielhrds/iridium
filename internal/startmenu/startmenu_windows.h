#pragma once
#include <stddef.h>

#ifdef __cplusplus
extern "C" {
#endif
long startmenu_folder(wchar_t **path, size_t *length);
void startmenu_free(wchar_t *path);
long startmenu_write(const wchar_t *path, const wchar_t *exe, const wchar_t *directory);
long startmenu_read(const wchar_t *path, wchar_t *target, size_t capacity);
long startmenu_remove(const wchar_t *path);
#ifdef __cplusplus
}
#endif
