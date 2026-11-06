#pragma once
#include <stdint.h>
#ifdef __cplusplus
extern "C" {
#endif
typedef struct video_baseline_state {
    uint64_t renders, skipped, restarts, video_drops, decoder_drops, video_resets, decoder_resets;
    uint64_t seek_id, seek_sent_ns, seek_started_ns, seek_restart_ns;
    int audio_active;
} video_baseline_state;
void video_baseline_read(video_baseline_state *state);
uint64_t video_baseline_now(void);
int video_baseline_test_counters(void);
#ifdef __cplusplus
}
#endif
