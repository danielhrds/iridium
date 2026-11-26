//go:build native_smoke && preview_baseline

#include "audio_drift_loopback_windows.h"
#include <windows.h>
#include <audioclient.h>
#include <mmdeviceapi.h>
#include <atomic>
#include <string.h>

namespace {
constexpr unsigned sample_rate = 44100;
constexpr unsigned bytes_per_frame = 4;

// Windows SDK AUDIOCLIENT_ACTIVATION_PARAMS for process loopback. The pinned
// MinGW SDK has the activation API but does not include its parameter header.
struct process_loopback_params {
    DWORD activation_type;
    DWORD process_id;
    DWORD process_loopback_mode;
};
static_assert(sizeof(process_loopback_params) == 12);

class activation final : public IActivateAudioInterfaceCompletionHandler {
    std::atomic<ULONG> references{1};
public:
    HANDLE complete = CreateEventW(nullptr, TRUE, FALSE, nullptr);
    IAudioClient *client = nullptr;
    HRESULT result = E_PENDING;
    ~activation() {
        if (client) client->Release();
        if (complete) CloseHandle(complete);
    }
    HRESULT STDMETHODCALLTYPE QueryInterface(REFIID iid, void **object) override {
        *object = nullptr;
        if (iid != __uuidof(IUnknown) && iid != __uuidof(IActivateAudioInterfaceCompletionHandler) && iid != __uuidof(IAgileObject))
            return E_NOINTERFACE;
        *object = static_cast<IActivateAudioInterfaceCompletionHandler *>(this);
        AddRef();
        return S_OK;
    }
    ULONG STDMETHODCALLTYPE AddRef() override { return ++references; }
    ULONG STDMETHODCALLTYPE Release() override {
        ULONG remaining = --references;
        if (!remaining) delete this;
        return remaining;
    }
    HRESULT STDMETHODCALLTYPE ActivateCompleted(IActivateAudioInterfaceAsyncOperation *operation) override {
        IUnknown *output = nullptr;
        HRESULT activated;
        result = operation->GetActivateResult(&activated, &output);
        if (SUCCEEDED(result)) result = activated;
        if (SUCCEEDED(result)) result = output ? output->QueryInterface(IID_PPV_ARGS(&client)) : E_POINTER;
        if (output) output->Release();
        SetEvent(complete);
        return S_OK;
    }
};
}

struct drift_loopback {
    IAudioClient *client = nullptr;
    IAudioCaptureClient *capture = nullptr;
    HANDLE event = nullptr;
    bool running = false;
    ~drift_loopback() {
        if (running) client->Stop();
        if (capture) capture->Release();
        if (client) client->Release();
        if (event) CloseHandle(event);
        CoUninitialize();
    }
};

extern "C" drift_loopback *drift_loopback_open(uint32_t *error) {
    HRESULT result = CoInitializeEx(nullptr, COINIT_MULTITHREADED);
    if (FAILED(result)) { *error = result; return nullptr; }
    auto capture = new drift_loopback;
    auto completion = new activation;
    IActivateAudioInterfaceAsyncOperation *operation = nullptr;
    process_loopback_params params = {1, GetCurrentProcessId(), 0}; // Include only this process tree.
    PROPVARIANT activation_params{};
    activation_params.vt = VT_BLOB;
    activation_params.blob = {sizeof(params), reinterpret_cast<BYTE *>(&params)};
    result = completion->complete ? ActivateAudioInterfaceAsync(L"VAD\\Process_Loopback", __uuidof(IAudioClient),
        &activation_params, completion, &operation) : HRESULT_FROM_WIN32(GetLastError());
    if (SUCCEEDED(result)) {
        DWORD wait = WaitForSingleObject(completion->complete, 5000);
        result = wait == WAIT_OBJECT_0 ? completion->result : HRESULT_FROM_WIN32(wait == WAIT_TIMEOUT ? ERROR_TIMEOUT : GetLastError());
        if (SUCCEEDED(result)) {
            capture->client = completion->client;
            capture->client->AddRef();
        }
    }
    if (operation) operation->Release();
    completion->Release();

    WAVEFORMATEX format = {WAVE_FORMAT_PCM, 2, sample_rate, sample_rate * bytes_per_frame, bytes_per_frame, 16, 0};
    if (SUCCEEDED(result)) result = capture->client->Initialize(AUDCLNT_SHAREMODE_SHARED,
        AUDCLNT_STREAMFLAGS_LOOPBACK | AUDCLNT_STREAMFLAGS_EVENTCALLBACK, 0, 0, &format, nullptr);
    if (SUCCEEDED(result)) result = capture->client->GetService(IID_PPV_ARGS(&capture->capture));
    if (SUCCEEDED(result)) {
        capture->event = CreateEventW(nullptr, FALSE, FALSE, nullptr);
        result = capture->event ? capture->client->SetEventHandle(capture->event) : HRESULT_FROM_WIN32(GetLastError());
    }
    if (SUCCEEDED(result)) result = capture->client->Start();
    if (SUCCEEDED(result)) { capture->running = true; return capture; }
    *error = result;
    delete capture;
    return nullptr;
}

extern "C" int drift_loopback_read(drift_loopback *capture, void *buffer, unsigned max_frames, drift_packet *packet, uint32_t *error) {
    UINT32 frames = 0;
    HRESULT result = capture->capture->GetNextPacketSize(&frames);
    if (SUCCEEDED(result) && !frames) {
        DWORD wait = WaitForSingleObject(capture->event, 20);
        if (wait == WAIT_TIMEOUT) return 0;
        if (wait == WAIT_FAILED) result = HRESULT_FROM_WIN32(GetLastError());
        else result = capture->capture->GetNextPacketSize(&frames);
    }
    if (FAILED(result)) { *error = result; return -1; }
    if (!frames) return 0;
    BYTE *samples;
    DWORD flags;
    result = capture->capture->GetBuffer(&samples, &frames, &flags, &packet->position, &packet->qpc_100ns);
    if (FAILED(result)) { *error = result; return -1; }
    if (result == AUDCLNT_S_BUFFER_EMPTY) return 0;
    if (frames <= max_frames) {
        if (flags & AUDCLNT_BUFFERFLAGS_SILENT) memset(buffer, 0, frames * bytes_per_frame);
        else memcpy(buffer, samples, frames * bytes_per_frame);
    }
    result = capture->capture->ReleaseBuffer(frames);
    if (SUCCEEDED(result) && frames > max_frames) result = HRESULT_FROM_WIN32(ERROR_INSUFFICIENT_BUFFER);
    if (FAILED(result)) { *error = result; return -1; }
    packet->frames = frames;
    packet->flags = flags;
    return 1;
}

extern "C" void drift_loopback_close(drift_loopback *capture) { delete capture; }

extern "C" uint64_t drift_qpc_100ns() {
    LARGE_INTEGER ticks, frequency;
    QueryPerformanceCounter(&ticks);
    QueryPerformanceFrequency(&frequency);
    return ticks.QuadPart / frequency.QuadPart * 10000000 + ticks.QuadPart % frequency.QuadPart * 10000000 / frequency.QuadPart;
}
