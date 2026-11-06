#pragma once
#include <stdint.h>
#ifdef __cplusplus
extern "C" {
#endif
typedef struct host_baseline_state {
    uint64_t presents, last_present_ns, present_ns, inputs, focus_losses, resizes;
} host_baseline_state;
void host_baseline_read(host_baseline_state *state);
void host_baseline_close(void);
#ifdef __cplusplus
}
#endif
