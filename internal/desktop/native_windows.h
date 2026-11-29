#pragma once
#include <stdint.h>
#ifdef __cplusplus
extern "C" {
#endif
int host_open(void *context);
enum { HOST_MESSAGES = 1, HOST_FRAME_AVAILABLE = 2, HOST_DIAGNOSTICS = 4 };
#define HOST_WAIT_INFINITE UINT32_MAX
int host_events(unsigned timeout_ms);
int host_wait_events(unsigned timeout_ms, int frame_pending);
int host_try_frame(unsigned timeout_ms);
int host_new_frame(void);
void host_draw(void);
void host_draw_cpu_decode_badge(int proxy);
int host_present(void);
unsigned host_close(void);
int host_graphics_lost(void);
int host_check_video_device(int creating);
unsigned host_close_graphics(void);
int host_open_graphics(void);
const char *host_error(void);
uintptr_t host_context(void);
uintptr_t host_window_handle(void);
unsigned host_wait_timeout(void);
void host_wake(void);
int host_focused(void);
int host_take_close_request(void);
void host_restore(void);
int host_take_drop(char **path);
void host_fatal_message(const char *utf8);
typedef enum { RECOVERY_SAVE = 1001, RECOVERY_REOPEN, RECOVERY_CLOSE } recovery_action;
int host_recovery_dialog(const char *message, int can_save, int unsaved);
typedef struct file_picker file_picker;
file_picker *picker_create(uintptr_t owner);
typedef enum { PICKER_MP4, PICKER_MKV, PICKER_PNG, PICKER_PROFILE, PICKER_DIAGNOSTICS } picker_format;
file_picker *picker_create_save(uintptr_t owner, picker_format format, const char *name);
file_picker *picker_create_export(uintptr_t owner, picker_format format, const char *name, const char *folder, const char *notice);
file_picker *picker_create_folder(uintptr_t owner, const char *folder);
file_picker *picker_create_profile(uintptr_t owner, int save);
typedef enum { PROJECT_OPEN = 1, PROJECT_SAVE, PROJECT_LOCATE, PROJECT_IMPORT_AUDIO } project_picker_mode;
file_picker *picker_create_project(uintptr_t owner, project_picker_mode mode, const char *name);
int picker_show(file_picker *picker);
void picker_cancel(file_picker *picker);
const char *picker_path(file_picker *picker);
const char *picker_error(file_picker *picker);
void picker_free(file_picker *picker);
int host_texture(int width, int height, const unsigned char *pixels);
uintptr_t host_texture_id(void);
void host_texture_release(void);
void host_trim_graphics(void);
int host_cache_usage(uint64_t *private_bytes, uint64_t *local_bytes);
uintptr_t host_thumbnail_create(int width, int height, const unsigned char *pixels);
void host_thumbnail_release(uintptr_t id);
void *host_device(void);
void *host_video_texture(void);
void host_clear_state(void);
uintptr_t signal_create(void);
int signal_set(uintptr_t signal);
int signal_wait(uintptr_t signal, unsigned timeout_ms);
int signal_close(uintptr_t signal);
#ifdef __cplusplus
}
#endif
