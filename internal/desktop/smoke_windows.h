//go:build native_smoke

#pragma once
#include <stdint.h>
#ifdef __cplusplus
extern "C" {
#endif
int smoke_load(const char *path);
void smoke_library_close(void);
const char *smoke_error(void);
void *smoke_player_create(void);
int smoke_option(void *player, const char *name, const char *value);
int smoke_initialize(void *player, uintptr_t signal);
void smoke_player_destroy(void *player);
int smoke_command(void *player, const char *name, const char *value);
typedef struct smoke_state {
    int idle, vo, paused, width, height, error;
    int64_t drops, decoder_drops;
    char decoder[32], version[96];
} smoke_state;
int smoke_poll(void *player, smoke_state *state);
int smoke_attach(void *player);
void smoke_detach(void);
int smoke_render(int discard);
void smoke_report_swap(void);
void smoke_window(int action, int width, int height);
uint32_t smoke_pixel(int x, int y);
typedef struct smoke_point { int x, y; } smoke_point;
int smoke_pixels(int video, const smoke_point *points, uint32_t *pixels, int count);
int smoke_capture_backbuffer(unsigned char *rgba, int capacity_bytes, int *out_w, int *out_h);
int smoke_drop(const char *first, const char *second);
int smoke_focus(int focused);
void smoke_dpi(unsigned dpi);
void smoke_mouse(int x, int y, int down);
int smoke_has_capture(void);
int smoke_lose_capture(void);
typedef struct smoke_monitor {
    int left, top, right, bottom;
    float scale;
} smoke_monitor;
int smoke_monitors(smoke_monitor *monitors, int capacity);
int smoke_preview_bounds(float bounds[8]);
int smoke_place_window(int x, int y, int width, int height);
#ifdef __cplusplus
}
#endif
