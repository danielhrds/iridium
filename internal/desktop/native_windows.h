#pragma once
#include <stdint.h>
#ifdef __cplusplus
extern "C" {
#endif
int host_open(void *context);
enum {
    HOST_FONT_UI = 0,
    HOST_FONT_UI_BOLD = 1,
    HOST_FONT_SMALL = 2,
    HOST_FONT_MONO = 3,
    HOST_FONT_MONO_BIG = 4
};
int host_load_fonts(
    const void *sans_regular, int sans_regular_size,
    const void *sans_semibold, int sans_semibold_size,
    const void *sans_medium, int sans_medium_size,
    const void *mono_regular, int mono_regular_size,
    const void *mono_medium, int mono_medium_size,
    const void *lucide, int lucide_size);
void host_push_font(int font_id, float size_base);
void host_pop_font(void);
int host_accent_button(const char *label, float width, float height);
void host_draw_logo(float x, float y, float size, int on_green);
void host_font_atlas_stats(int *font_count, int *tex_count, int *width, int *height, uint64_t *bytes);
const char *host_font_loader_name(void);
void host_window_minimize(void);
void host_window_toggle_maximize(void);
int host_window_is_maximized(void);
void host_window_close(void);
void host_set_titlebar_layout(float height, const float *rects, int rect_count);
void host_dock_node_hide_tab_bar(unsigned int node_id);
typedef struct {
    float x0, y0, x1, y1;
    uint32_t col;
} host_wave_rect;
void host_draw_waveform_batch(float ox, float oy, const host_wave_rect *rects, int count);
uintptr_t host_thumb_atlas_init(int cols, int rows, int cell_w, int cell_h);
int host_thumb_atlas_upload(int slot, int w, int h, const unsigned char *pixels);
void host_thumb_atlas_release(void);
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
