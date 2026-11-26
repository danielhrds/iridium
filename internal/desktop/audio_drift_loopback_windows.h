#pragma once
#include <stdint.h>
#ifdef __cplusplus
extern "C" {
#endif
typedef struct drift_loopback drift_loopback;
typedef struct drift_packet {
    uint64_t position, qpc_100ns;
    uint32_t frames, flags;
} drift_packet;
drift_loopback *drift_loopback_open(uint32_t *error);
int drift_loopback_read(drift_loopback *capture, void *buffer, unsigned max_frames, drift_packet *packet, uint32_t *error);
void drift_loopback_close(drift_loopback *capture);
uint64_t drift_qpc_100ns(void);
#ifdef __cplusplus
}
#endif
