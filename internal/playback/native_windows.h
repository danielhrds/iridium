#pragma once
#include <stdint.h>
#ifdef __cplusplus
extern "C" {
#endif
typedef struct video_client video_client;
uintptr_t video_library_open(const char *path, char *error, int capacity);
int video_library_close(uintptr_t library);
typedef struct video_renderer video_renderer;
typedef struct video_audio_track {
    int64_t stream, id;
    int selected;
} video_audio_track;
enum { VIDEO_EVENT_BATCH_LIMIT = 64 };
typedef struct video_state {
    int idle, video, paused, loaded, ended, error;
    int seekable, seeking, eof, position_valid, duration_valid;
    int pause_error, move_error;
    int64_t width, height, rotation, drops, decoder_drops;
    uint64_t pause_reply, move_reply, restart;
    double aspect, position, duration;
    char decoder[32];
    double audio_pts;
    uint64_t audio_received, audio_delivery_ns;
    int audio_updated, state_changed;
#ifdef VIDEO_EDITOR_BASELINE
    double clock_playback;
    uint64_t clock_playback_at;
    int clock_enabled, clock_wasapi, clock_rate;
#endif
} video_state;
video_client *video_client_open(const char *path, char *error, int capacity);
int video_option(video_client *client, const char *name, const char *value);
int video_initialize(video_client *client, int audio_only);
int video_observe_audio_clock(video_client *client, int enabled);
int video_command(video_client *client, uint64_t request, const char *a, const char *b, const char *c);
int video_audio_tracks(video_client *client, video_audio_track *tracks, int capacity);
int video_set_property(video_client *client, const char *name, const char *value);
int video_output_volume(video_client *client, double *volume);
int video_float_audio_output(video_client *client);
int video_poll(video_client *client, video_state *state, int forward_step);
void video_error(video_client *client, int code, char *error, int capacity);
void video_signal(video_client *client);
int video_wait(video_client *client, unsigned milliseconds);
int video_client_close(video_client *client);
video_renderer *video_renderer_open(video_client *client, uintptr_t device, uintptr_t window, char *error, int capacity);
int video_render(video_renderer *renderer, uintptr_t target, int force, int skip, int wait_for_target);
void video_swap(video_renderer *renderer);
void video_renderer_close(video_renderer *renderer);
#ifdef __cplusplus
}
#endif
