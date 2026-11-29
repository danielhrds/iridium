#include "native_windows.h"
#include "imgui.h"
#include "imgui_internal.h"
#include "imgui_impl_win32.h"
#include "imgui_impl_dx11.h"
#include <windows.h>
#include <shellapi.h>
#include <dwmapi.h>
#include <d3d11_4.h>
#include <d3d10.h>
#include <dxgi1_4.h>
#include <psapi.h>
#include <atomic>
#include <stdio.h>
#include <stdlib.h>
#include <string>
#include <string.h>
#ifdef VIDEO_EDITOR_BASELINE
#include "baseline_windows.h"
#include <chrono>
static std::atomic<uint64_t> baseline_presents, baseline_last_present, baseline_present_ns;
static std::atomic<uint64_t> baseline_inputs, baseline_focus_losses, baseline_resizes;
static uint64_t baseline_now() {
    return std::chrono::duration_cast<std::chrono::nanoseconds>(std::chrono::steady_clock::now().time_since_epoch()).count();
}
extern "C" void host_baseline_read(host_baseline_state *s) {
    *s={baseline_presents.load(),baseline_last_present.load(),baseline_present_ns.load(),
        baseline_inputs.load(),baseline_focus_losses.load(),baseline_resizes.load()};
}
#endif

extern IMGUI_IMPL_API LRESULT ImGui_ImplWin32_WndProcHandler(HWND, UINT, WPARAM, LPARAM);
extern "C" void desktop_resize_frame(void);

namespace {
const wchar_t *window_class = L"VideoEditorD3D11";
HWND window;
ID3D11Device *device;
IDXGIAdapter3 *cache_adapter;
ID3D11DeviceContext *immediate;
IDXGISwapChain *swapchain;
constexpr UINT swapchain_flags = DXGI_SWAP_CHAIN_FLAG_FRAME_LATENCY_WAITABLE_OBJECT;
HANDLE frame_latency;
HANDLE device_removed;
ID3D11Device4 *device_notifications;
DWORD device_cookie;
bool device_event_registered;
// The host thread holds this reservation until Present or swapchain teardown.
bool frame_reserved;
ID3D11RenderTargetView *backbuffer;
ID3D11Texture2D *texture;
ID3D11ShaderResourceView *view;
UINT resize_width, resize_height;
bool platform_ready, renderer_ready, closing, close_requested, minimized, registered;
bool cloaked, resizing;
HWINEVENTHOOK cloak_hook;
bool focused, graphics_lost;
bool diagnostics_requested;
std::wstring dropped_path;
const char *drop_error;
std::atomic<HWND> wake_window{nullptr};
std::atomic<bool> wake_pending{false};
char error_text[320];
#ifdef VIDEO_EDITOR_NATIVE_TESTS
char test_failure[48];
HRESULT test_result = DXGI_ERROR_DEVICE_REMOVED;
std::atomic<uint64_t> test_frames, test_presents;
bool fail_operation(const char *name) {
    if (strcmp(name, test_failure)) return false;
    test_failure[0] = 0;
    return true;
}
#define GRAPHICS_RESULT(name, call) (fail_operation(name) ? test_result : (call))
#else
#define GRAPHICS_RESULT(name, call) (call)
#endif

template<typename T> void release(T *&object) {
    if (object) { object->Release(); object = nullptr; }
}
bool checked(HRESULT result, const char *operation) {
    if (SUCCEEDED(result)) return true;
    HRESULT removed = device ? device->GetDeviceRemovedReason() : S_OK;
    if (!graphics_lost) {
        graphics_lost = result == DXGI_ERROR_DEVICE_REMOVED || result == DXGI_ERROR_DEVICE_RESET || FAILED(removed);
        snprintf(error_text, sizeof(error_text), "%s failed: HRESULT 0x%08lx; device reason 0x%08lx.",
                 operation, (unsigned long)result, (unsigned long)removed);
    }
    return false;
}
template<typename T> HRESULT verify_multithread_protection(T *multithread, bool enable) {
    if (enable) multithread->SetMultithreadProtected(TRUE);
    bool protected_now = multithread->GetMultithreadProtected() != FALSE;
    multithread->Release();
    return protected_now ? S_OK : E_FAIL;
}
HRESULT multithread_protection(bool enable) {
    ID3D11Multithread *context_multithread = nullptr;
    HRESULT result = GRAPHICS_RESULT("QueryInterface(ID3D11Multithread)",
        immediate->QueryInterface(__uuidof(ID3D11Multithread), (void **)&context_multithread));
    if (SUCCEEDED(result)) return verify_multithread_protection(context_multithread, enable);

    ID3D10Multithread *device_multithread = nullptr;
    result = device->QueryInterface(__uuidof(ID3D10Multithread), (void **)&device_multithread);
    if (FAILED(result)) return result;
    return verify_multithread_protection(device_multithread, enable);
}
bool win_error(const char *operation) {
    snprintf(error_text, sizeof(error_text), "%s failed: Win32 error %lu", operation, GetLastError());
    return false;
}
int utf8_path(const wchar_t *wide, char **path) {
    int size = WideCharToMultiByte(CP_UTF8, WC_ERR_INVALID_CHARS, wide, -1, nullptr, 0, nullptr, nullptr);
    if (!size) { win_error("Convert file path"); return -1; }
    *path = (char *)malloc(size);
    if (!*path) { snprintf(error_text, sizeof(error_text), "Cannot allocate file path"); return -1; }
    if (!WideCharToMultiByte(CP_UTF8, WC_ERR_INVALID_CHARS, wide, -1, *path, size, nullptr, nullptr)) {
        free(*path); *path = nullptr; win_error("Convert file path"); return -1;
    }
    return 1;
}
bool setup_graphics_waits() {
    IDXGISwapChain2 *swapchain2 = nullptr;
    HRESULT result = GRAPHICS_RESULT("QueryInterface(IDXGISwapChain2)",
        swapchain->QueryInterface(__uuidof(IDXGISwapChain2), (void **)&swapchain2));
    if (!checked(result, "QueryInterface(IDXGISwapChain2)")) return false;
    result = GRAPHICS_RESULT("SetMaximumFrameLatency", swapchain2->SetMaximumFrameLatency(1));
    if (SUCCEEDED(result)) frame_latency = swapchain2->GetFrameLatencyWaitableObject();
    release(swapchain2);
    if (!checked(result, "SetMaximumFrameLatency")) return false;
    if (!frame_latency) {
        snprintf(error_text, sizeof(error_text), "DXGI frame latency waitable object is unavailable.");
        return false;
    }

    // Device removal must wake a host waiting for frame capacity.
    result = device->QueryInterface(__uuidof(ID3D11Device4), (void **)&device_notifications);
    if (!checked(result, "QueryInterface(ID3D11Device4)")) return false;
    device_removed = CreateEventW(nullptr, FALSE, FALSE, nullptr);
    if (!device_removed) return win_error("Create device removal event");
    result = device_notifications->RegisterDeviceRemovedEvent(device_removed, &device_cookie);
    device_event_registered = SUCCEEDED(result);
    return checked(result, "RegisterDeviceRemovedEvent");
}
void close_graphics_waits() {
    if (device_event_registered) device_notifications->UnregisterDeviceRemoved(device_cookie);
    device_event_registered = false;
    release(device_notifications);
    if (device_removed) CloseHandle(device_removed);
    if (frame_latency) CloseHandle(frame_latency);
    device_removed = frame_latency = nullptr;
    frame_reserved = false;
}
bool frame_available() {
    return minimized || cloaked || frame_reserved;
}
void report_device_removal() {
    HRESULT reason = device->GetDeviceRemovedReason();
    checked(FAILED(reason) ? reason : DXGI_ERROR_DEVICE_REMOVED, "Device removal event");
}
bool create_backbuffer() {
    ID3D11Texture2D *buffer = nullptr;
    if (!checked(GRAPHICS_RESULT("GetBuffer", swapchain->GetBuffer(0, __uuidof(ID3D11Texture2D), (void **)&buffer)), "GetBuffer")) return false;
    HRESULT result = GRAPHICS_RESULT("CreateRenderTargetView", device->CreateRenderTargetView(buffer, nullptr, &backbuffer));
    release(buffer);
    return checked(result, "CreateRenderTargetView");
}
bool refresh_cloak() {
    DWORD flags = 0;
    // Keep rendering if the DWM query fails or there is no hook to wake us.
    bool hidden = SUCCEEDED(DwmGetWindowAttribute(window, DWMWA_CLOAKED, &flags, sizeof(flags))) && cloak_hook && flags != 0;
    if (cloaked == hidden) return false;
    cloaked = hidden;
    if (resizing) {
        if (cloaked) KillTimer(window, 1);
        else SetTimer(window, 1, 16, nullptr);
    }
    return true;
}
void CALLBACK window_cloak_changed(HWINEVENTHOOK hook, DWORD event, HWND hwnd, LONG object, LONG child, DWORD, DWORD) {
    if (hook != cloak_hook || hwnd != window || object != OBJID_WINDOW || child != 0) return;
    if (refresh_cloak() || event == EVENT_OBJECT_UNCLOAKED) host_wake();
}
void scale_style(float scale) {
    auto &style = ImGui::GetStyle();
    float text_scale = style.FontScaleMain;
    style = ImGuiStyle();
    ImGui::StyleColorsDark();
    style.ScaleAllSizes(scale);
    style.FontScaleDpi = scale;
    style.FontScaleMain = text_scale;
}
LRESULT CALLBACK window_proc(HWND hwnd, UINT message, WPARAM wparam, LPARAM lparam) {
#ifdef VIDEO_EDITOR_BASELINE
    if ((message>=WM_KEYFIRST && message<=WM_KEYLAST) ||
        (message>=WM_MOUSEFIRST && message<=WM_MOUSELAST)) ++baseline_inputs;
    if (message==WM_KILLFOCUS) ++baseline_focus_losses;
    if (message==WM_SIZE) ++baseline_resizes;
#endif
    if (message == WM_KEYDOWN && wparam == 'D' && !(lparam & (1L << 30)) &&
        (GetKeyState(VK_CONTROL) & 0x8000) && (GetKeyState(VK_SHIFT) & 0x8000) &&
        !(GetKeyState(VK_MENU) & 0x8000) && !(GetKeyState(VK_LWIN) & 0x8000) &&
        !(GetKeyState(VK_RWIN) & 0x8000)) diagnostics_requested = true;
    if (platform_ready && ImGui_ImplWin32_WndProcHandler(hwnd, message, wparam, lparam)) return 1;
    switch (message) {
    case WM_SETFOCUS: focused=true; return 0;
    case WM_KILLFOCUS: focused=false; return 0;
    case WM_CAPTURECHANGED:
        if (platform_ready && (HWND)lparam != hwnd) {
            for (int button=0; button<ImGuiMouseButton_COUNT; ++button)
                ImGui::GetIO().AddMouseButtonEvent(button, false);
        }
        return 0;
    case WM_APP + 1: wake_pending.store(false); return 0;
    case WM_ENTERSIZEMOVE:
        resizing = true;
        if (!cloaked) SetTimer(hwnd, 1, 16, nullptr);
        return 0;
    case WM_EXITSIZEMOVE:
        resizing = false;
        KillTimer(hwnd, 1);
        return 0;
    case WM_TIMER:
        if (wparam == 1) {
            if (!cloaked) desktop_resize_frame();
            return 0;
        }
        break;
    case WM_PAINT: {
        PAINTSTRUCT paint;
        BeginPaint(hwnd, &paint); EndPaint(hwnd, &paint); return 0;
    }
    case WM_SIZE:
        minimized = wparam == SIZE_MINIMIZED;
        if (!minimized) { resize_width = LOWORD(lparam); resize_height = HIWORD(lparam); }
        return 0;
    case WM_GETMINMAXINFO: {
        auto limits = (MINMAXINFO *)lparam;
        float scale = ImGui_ImplWin32_GetDpiScaleForHwnd(hwnd);
        limits->ptMinTrackSize = {(LONG)(640 * scale), (LONG)(360 * scale)}; return 0;
    }
    case WM_DPICHANGED: {
        scale_style(HIWORD(wparam) / 96.0f);
        const RECT *bounds = (const RECT *)lparam;
        SetWindowPos(hwnd, nullptr, bounds->left, bounds->top, bounds->right-bounds->left,
                     bounds->bottom-bounds->top, SWP_NOZORDER | SWP_NOACTIVATE);
        return 0;
    }
    case WM_SYSCOMMAND:
        if ((wparam & 0xfff0) == SC_KEYMENU) return 0;
        break;
    case WM_DROPFILES: {
        HDROP drop = (HDROP)wparam;
        dropped_path.clear(); drop_error = nullptr;
        if (DragQueryFileW(drop, 0xffffffff, nullptr, 0) != 1) {
            drop_error = "Drop one video at a time.";
        } else {
            UINT length = DragQueryFileW(drop, 0, nullptr, 0);
            if (!length || length >= 32768) {
                drop_error = "The dropped path is invalid or too long.";
            } else {
                dropped_path.resize(length + 1);
                if (DragQueryFileW(drop, 0, &dropped_path[0], length + 1) != length) {
                    dropped_path.clear(); drop_error = "Cannot read the dropped file path.";
                } else dropped_path.resize(length);
            }
        }
        DragFinish(drop);
        return 0;
    }
    case WM_CLOSE: close_requested = true; return 0;
    case WM_DESTROY: closing = true; return 0;
#ifdef VIDEO_EDITOR_BASELINE
    case WM_APP + 2: closing = true; return 0;
#endif
    }
    return DefWindowProcW(hwnd, message, wparam, lparam);
}
}
extern "C" int host_open(void *context) {
    error_text[0] = 0;
    if (window || device) { snprintf(error_text, sizeof(error_text), "Desktop host is already open"); return 0; }
    closing = close_requested = minimized = focused = cloaked = resizing = false;
    diagnostics_requested = false;
    resize_width = resize_height = 0;
    wake_pending.store(false);
    dropped_path.clear(); drop_error = nullptr;
    if (!context || context != ImGui::GetCurrentContext() || !IMGUI_CHECKVERSION()) {
        snprintf(error_text, sizeof(error_text), "Go/native ImGui context or ABI mismatch"); return 0;
    }
    ImGui_ImplWin32_EnableDpiAwareness();
    WNDCLASSEXW wc = {};
    wc.cbSize = sizeof(wc); wc.style = CS_CLASSDC; wc.lpfnWndProc = window_proc;
    wc.hInstance = GetModuleHandleW(nullptr); wc.lpszClassName = window_class;
    wc.hCursor = LoadCursor(nullptr, IDC_ARROW);
    if (!RegisterClassExW(&wc)) return win_error("RegisterClassExW");
    registered = true;
    window = CreateWindowExW(0, window_class, L"Video Editor", WS_OVERLAPPEDWINDOW,
                            CW_USEDEFAULT, CW_USEDEFAULT, 960, 640, nullptr, nullptr, wc.hInstance, nullptr);
    if (!window) return win_error("CreateWindowExW");
    scale_style(ImGui_ImplWin32_GetDpiScaleForHwnd(window));
    ImGui::GetIO().ConfigFlags |= ImGuiConfigFlags_NavEnableKeyboard | ImGuiConfigFlags_DockingEnable;
    // Settings will own layout persistence; never write into the working directory.
    ImGui::GetIO().IniFilename = nullptr;
    if (!host_open_graphics()) return 0;
    wake_window.store(window);
    DragAcceptFiles(window, TRUE);
#ifdef VIDEO_EDITOR_NATIVE_TESTS
    // Tests own focus through messages, so the desktop stays usable while they run.
    ShowWindow(window, SW_SHOWNOACTIVATE);
    SendMessageW(window, WM_SETFOCUS, 0, 0);
#else
    ShowWindow(window, SW_SHOW);
#endif
    return 1;
}
extern "C" int host_open_graphics() {
    graphics_lost = false;
    error_text[0] = 0;
    DXGI_SWAP_CHAIN_DESC description = {};
    description.BufferCount = 2; description.BufferDesc.Format = DXGI_FORMAT_R8G8B8A8_UNORM;
    description.BufferUsage = DXGI_USAGE_RENDER_TARGET_OUTPUT;
    description.OutputWindow = window; description.SampleDesc.Count = 1;
    description.Windowed = TRUE; description.SwapEffect = DXGI_SWAP_EFFECT_FLIP_DISCARD;
    description.Flags = swapchain_flags;
    D3D_FEATURE_LEVEL requested = D3D_FEATURE_LEVEL_11_0;
    if (!checked(GRAPHICS_RESULT("D3D11CreateDeviceAndSwapChain", D3D11CreateDeviceAndSwapChain(nullptr, D3D_DRIVER_TYPE_HARDWARE, nullptr,
        D3D11_CREATE_DEVICE_BGRA_SUPPORT, &requested, 1, D3D11_SDK_VERSION, &description,
        &swapchain, &device, nullptr, &immediate)), "D3D11CreateDeviceAndSwapChain")) return 0;
    // mpv's hardware decoder uses the shared D3D11 device from other threads.
    if (!checked(GRAPHICS_RESULT("EnableD3D11MultithreadProtection", multithread_protection(true)),
                 "Enable D3D11 multithread protection (ID3D11Multithread or ID3D10Multithread)")) return 0;
    if (!setup_graphics_waits() || !create_backbuffer()) return 0;
    platform_ready = ImGui_ImplWin32_Init(window);
    if (!platform_ready) { snprintf(error_text, sizeof(error_text), "ImGui Win32 initialization failed"); return 0; }
    renderer_ready = ImGui_ImplDX11_Init(device, immediate);
    if (!renderer_ready) { snprintf(error_text, sizeof(error_text), "ImGui DX11 initialization failed"); return 0; }
    cloak_hook = SetWinEventHook(EVENT_OBJECT_CLOAKED, EVENT_OBJECT_UNCLOAKED, nullptr,
                                 window_cloak_changed, GetCurrentProcessId(), 0, WINEVENT_OUTOFCONTEXT);
    refresh_cloak();
    resize_width = resize_height = 0;
    return 1;
}
static int wait_events(unsigned timeout_ms, bool frame_pending, bool watch_removal) {
    HANDLE handles[2];
    DWORD count = 0;
    if (watch_removal && device_removed) handles[count++] = device_removed;
    const bool wait_for_frame = frame_pending && !frame_available() && frame_latency;
    if (wait_for_frame) handles[count++] = frame_latency;
    if (frame_pending && !wait_for_frame) timeout_ms = 0;
    if (timeout_ms || count) {
        DWORD result = MsgWaitForMultipleObjectsEx(count, handles, timeout_ms, QS_ALLINPUT, MWMO_INPUTAVAILABLE);
        if (result == WAIT_FAILED) { win_error("MsgWaitForMultipleObjectsEx"); return -2; }
        if (result < WAIT_OBJECT_0 + count) {
            if (handles[result - WAIT_OBJECT_0] == device_removed) {
                report_device_removal();
                return -2;
            }
            frame_reserved = true;
        }
    }
    MSG message;
    int events = 0;
    while (PeekMessageW(&message, nullptr, 0, 0, PM_REMOVE)) {
        TranslateMessage(&message); DispatchMessageW(&message); events |= HOST_MESSAGES;
        if (message.message == WM_QUIT) closing = true;
    }
    if (closing) return -1;
    if (diagnostics_requested && watch_removal) {
        events |= HOST_DIAGNOSTICS | HOST_MESSAGES;
        diagnostics_requested = false;
    }
    return events | (frame_available() ? HOST_FRAME_AVAILABLE : 0);
}
extern "C" int host_wait_events(unsigned timeout_ms, int frame_pending) {
    if (graphics_lost) return -2;
    return wait_events(timeout_ms, frame_pending != 0, true);
}
extern "C" int host_events(unsigned timeout_ms) {
    // Cleanup keeps pumping messages after device removal.
    int events = wait_events(timeout_ms, false, false);
    return events < 0 ? events : events & HOST_MESSAGES;
}
extern "C" int host_try_frame(unsigned timeout_ms) {
    if (graphics_lost) return -1;
    if (frame_available()) return 1;
    HANDLE handles[] = {device_removed, frame_latency};
    DWORD result = WaitForMultipleObjects(2, handles, FALSE, timeout_ms);
    if (result == WAIT_OBJECT_0) { report_device_removal(); return -1; }
    if (result == WAIT_OBJECT_0 + 1) { frame_reserved = true; return 1; }
    if (result == WAIT_TIMEOUT) return 0;
    win_error("Wait for swapchain");
    return -1;
}
extern "C" int host_new_frame() {
#ifdef VIDEO_EDITOR_NATIVE_TESTS
    ++test_frames;
#endif
    if (graphics_lost) return -1;
    if (minimized || cloaked) return 0;
    if (!frame_reserved) { snprintf(error_text, sizeof(error_text), "DXGI frame capacity was not reserved."); return -1; }
    if (resize_width && resize_height) {
        immediate->ClearState(); release(backbuffer);
        if (!checked(GRAPHICS_RESULT("ResizeBuffers", swapchain->ResizeBuffers(0, resize_width, resize_height, DXGI_FORMAT_UNKNOWN, swapchain_flags)), "ResizeBuffers")) return -1;
        resize_width = resize_height = 0;
        if (!create_backbuffer()) return -1;
    }
    ImGui_ImplDX11_NewFrame(); ImGui_ImplWin32_NewFrame(); return 1;
}
extern "C" void host_draw() {
    if (graphics_lost) return;
    const float black[4] = {0.03f, 0.03f, 0.03f, 1};
    immediate->OMSetRenderTargets(1, &backbuffer, nullptr);
    immediate->ClearRenderTargetView(backbuffer, black);
    ImGui_ImplDX11_RenderDrawData(ImGui::GetDrawData());
}
extern "C" void host_draw_cpu_decode_badge(int proxy) {
    const char *label = "CPU";
    ImDrawList *draw = ImGui::GetWindowDrawList();
    const ImVec2 text = ImGui::CalcTextSize(label);
    const ImVec2 padding = ImGui::GetStyle().FramePadding;
    const ImVec2 clip_min = draw->GetClipRectMin();
    const ImVec2 clip_max = draw->GetClipRectMax();
    const ImVec2 end(clip_max.x - padding.x, clip_min.y + text.y + 3 * padding.y);
    const ImVec2 start(end.x - text.x - 2 * padding.x, clip_min.y + padding.y);
    if (start.x < clip_min.x || end.y > clip_max.y) return;
    draw->AddRectFilled(start, end, ImGui::GetColorU32(ImGuiCol_PopupBg), padding.y);
    draw->AddText(ImVec2(start.x + padding.x, start.y + padding.y), ImGui::GetColorU32(ImGuiCol_Text), label);
    if (ImGui::IsWindowHovered() && ImGui::IsMouseHoveringRect(start, end)) {
        ImGui::SetTooltip("%s", proxy
            ? "D3D11VA decoding is unavailable for this proxy. CPU decoding can slow preview seeking. You can switch to Original in Source."
            : "D3D11VA decoding is unavailable for this video stream. Preview is using the CPU.");
    }
}
extern "C" int host_present() {
    if (graphics_lost) return 0;
#ifdef VIDEO_EDITOR_BASELINE
    uint64_t start=baseline_now();
#endif
    frame_reserved = false;
    int success=checked(GRAPHICS_RESULT("Present", swapchain->Present(1, 0)), "Present");
#ifdef VIDEO_EDITOR_NATIVE_TESTS
    ++test_presents;
#endif
#ifdef VIDEO_EDITOR_BASELINE
    uint64_t end=baseline_now();
    if (success) { baseline_present_ns.fetch_add(end-start); baseline_last_present.store(end); ++baseline_presents; }
#endif
    return success;
}
extern "C" void host_wake() {
    HWND target = wake_window.load();
    if (target && !wake_pending.exchange(true) && !PostMessageW(target, WM_APP+1, 0, 0)) wake_pending.store(false);
}
#ifdef VIDEO_EDITOR_BASELINE
extern "C" void host_baseline_close() {
    // Benchmarks end without the interactive close confirmation.
    if (HWND target = wake_window.load()) PostMessageW(target, WM_APP + 2, 0, 0);
}
#endif
extern "C" int host_take_close_request() {
    bool requested = close_requested;
    close_requested = false;
    return requested;
}
extern "C" void host_restore() {
    if (!window) return;
#ifdef VIDEO_EDITOR_NATIVE_TESTS
    if (IsIconic(window)) ShowWindow(window, SW_SHOWNOACTIVATE);
#else
    if (IsIconic(window)) ShowWindow(window, SW_RESTORE);
    SetForegroundWindow(window);
#endif
}
extern "C" int host_focused() { return focused; }
extern "C" int host_take_drop(char **path) {
    *path = nullptr;
    if (drop_error) {
        snprintf(error_text, sizeof(error_text), "%s", drop_error); drop_error = nullptr;
        return -1;
    }
    if (dropped_path.empty()) return 0;
    int result = utf8_path(dropped_path.c_str(), path);
    dropped_path.clear();
    return result;
}
extern "C" unsigned host_wait_timeout() {
    if (minimized || cloaked) return INFINITE;
    const ImGuiContext &context = *ImGui::GetCurrentContext();
    const ImGuiInputTextState &text = context.InputTextState;
    if (!context.IO.ConfigInputTextCursorBlink || !text.ID || context.ActiveId != text.ID ||
        context.ActiveIdIsAlive != text.ID) return INFINITE;

    // InputTextEx draws on for 0.80 s of each 1.20 s cycle. User input
    // resets CursorAnim below zero to keep the caret visible longer.
    constexpr float period = 1.20f, visible = 0.80f;
    const float phase = text.CursorAnim < 0 ? text.CursorAnim : ImFmod(text.CursorAnim, period);
    const float remaining = (phase <= visible ? visible : period) - phase;
    return ImMax(1u, static_cast<unsigned>(ImCeil(remaining * 1000.0f)));
}
extern "C" uintptr_t host_context() { return (uintptr_t)ImGui::GetCurrentContext(); }
extern "C" uintptr_t host_window_handle() { return (uintptr_t)window; }
extern "C" const char *host_error() { return error_text; }
extern "C" int host_graphics_lost() { return graphics_lost; }
extern "C" int host_check_video_device(int creating) {
    if (graphics_lost || !device) return graphics_lost;
    const char *operation = creating ? "mpv_render_context_create" : "mpv_render_context_render";
    HRESULT reason = GRAPHICS_RESULT(operation, device->GetDeviceRemovedReason());
    if (FAILED(reason)) checked(reason, operation);
    return graphics_lost;
}
extern "C" void host_clear_state() { immediate->ClearState(); }
extern "C" void *host_device() { return device; }
extern "C" void *host_video_texture() { return texture; }
extern "C" void host_texture_release() {
    if (immediate) immediate->ClearState();
    release(view); release(texture);
}
extern "C" void host_trim_graphics() {
    if (!device || !immediate || graphics_lost) return;
    IDXGIDevice3 *dxgi = nullptr;
    if (FAILED(device->QueryInterface(IID_PPV_ARGS(&dxgi)))) return;
    immediate->ClearState();
    dxgi->Trim();
    dxgi->Release();
}
extern "C" int host_cache_usage(uint64_t *private_bytes, uint64_t *local_bytes) {
    PROCESS_MEMORY_COUNTERS_EX counters{};
    if (!K32GetProcessMemoryInfo(GetCurrentProcess(), reinterpret_cast<PROCESS_MEMORY_COUNTERS *>(&counters), sizeof(counters))) return 0;
    *private_bytes = counters.PrivateUsage;
    if (!local_bytes) return 1;
    if (!device || graphics_lost) return 0;
    if (!cache_adapter) {
        IDXGIDevice *dxgi = nullptr;
        if (FAILED(device->QueryInterface(IID_PPV_ARGS(&dxgi)))) return 0;
        IDXGIAdapter *adapter = nullptr;
        const HRESULT result = dxgi->GetAdapter(&adapter);
        dxgi->Release();
        if (FAILED(result)) return 0;
        const HRESULT query = adapter->QueryInterface(IID_PPV_ARGS(&cache_adapter));
        adapter->Release();
        if (FAILED(query)) return 0;
    }
    DXGI_QUERY_VIDEO_MEMORY_INFO local{};
    if (FAILED(cache_adapter->QueryVideoMemoryInfo(0, DXGI_MEMORY_SEGMENT_GROUP_LOCAL, &local))) return 0;
    *local_bytes = local.CurrentUsage;
    return 1;
}
extern "C" int host_texture(int width, int height, const unsigned char *pixels) {
    if (graphics_lost) return 0;
    if (width < 1 || height < 1 || width > D3D11_REQ_TEXTURE2D_U_OR_V_DIMENSION || height > D3D11_REQ_TEXTURE2D_U_OR_V_DIMENSION) {
        snprintf(error_text, sizeof(error_text), "Unsupported D3D11 texture dimensions"); return 0;
    }
    host_texture_release();
    D3D11_TEXTURE2D_DESC description = {};
    description.Width = width; description.Height = height;
    description.MipLevels = description.ArraySize = description.SampleDesc.Count = 1;
    description.Format = DXGI_FORMAT_R8G8B8A8_UNORM;
    description.Usage = D3D11_USAGE_DEFAULT;
    description.BindFlags = D3D11_BIND_RENDER_TARGET | D3D11_BIND_SHADER_RESOURCE;
    D3D11_SUBRESOURCE_DATA initial = {};
    initial.pSysMem = pixels; initial.SysMemPitch = width * 4;
    if (!checked(GRAPHICS_RESULT("CreateTexture2D", device->CreateTexture2D(&description, pixels ? &initial : nullptr, &texture)), "CreateTexture2D")) return 0;
    if (!checked(GRAPHICS_RESULT("CreateShaderResourceView", device->CreateShaderResourceView(texture, nullptr, &view)), "CreateShaderResourceView")) {
        host_texture_release(); return 0;
    }
    return 1;
}
extern "C" uintptr_t host_texture_id() { return (uintptr_t)view; }
extern "C" uintptr_t host_thumbnail_create(int width, int height, const unsigned char *pixels) {
    if (graphics_lost) return 0;
    D3D11_TEXTURE2D_DESC description = {};
    description.Width = width; description.Height = height;
    description.MipLevels = description.ArraySize = description.SampleDesc.Count = 1;
    description.Format = DXGI_FORMAT_R8G8B8A8_UNORM;
    description.Usage = D3D11_USAGE_IMMUTABLE;
    description.BindFlags = D3D11_BIND_SHADER_RESOURCE;
    D3D11_SUBRESOURCE_DATA initial = {pixels, static_cast<UINT>(width * 4), 0};
    ID3D11Texture2D *image = nullptr;
    ID3D11ShaderResourceView *image_view = nullptr;
    if (!checked(GRAPHICS_RESULT("CreateThumbnailTexture", device->CreateTexture2D(&description, &initial, &image)), "CreateThumbnailTexture")) return 0;
    HRESULT result = GRAPHICS_RESULT("CreateThumbnailView", device->CreateShaderResourceView(image, nullptr, &image_view));
    image->Release();
    return checked(result, "CreateThumbnailView") ? reinterpret_cast<uintptr_t>(image_view) : 0;
}
extern "C" void host_thumbnail_release(uintptr_t id) {
    reinterpret_cast<ID3D11ShaderResourceView *>(id)->Release();
}
extern "C" unsigned host_close_graphics() {
    if (cloak_hook) {
        UnhookWinEvent(cloak_hook);
        cloak_hook = nullptr;
    }
    // The DX11 backend tears down ImGui platform windows as well. Reinitialize
    // both backends on reopen so the main viewport has its Win32 state again.
    if (renderer_ready) ImGui_ImplDX11_Shutdown();
    if (platform_ready) ImGui_ImplWin32_Shutdown();
    renderer_ready = platform_ready = false;
    host_texture_release();
    if (immediate && device && device->GetDeviceRemovedReason() == S_OK) immediate->Flush();
    close_graphics_waits();
    release(cache_adapter);
    release(backbuffer); release(swapchain); release(immediate);
    unsigned remaining = 0;
    if (device) { remaining = device->Release(); device = nullptr; }
    return remaining;
}
extern "C" unsigned host_close() {
    wake_window.store(nullptr);
    if (window) KillTimer(window, 1);
    if (window) DragAcceptFiles(window, FALSE);
    unsigned remaining = host_close_graphics();
    if (window) { DestroyWindow(window); window = nullptr; }
    if (registered) { UnregisterClassW(window_class, GetModuleHandleW(nullptr)); registered = false; }
    dropped_path.clear(); drop_error = nullptr;
    graphics_lost = false;
    return remaining;
}
extern "C" void host_fatal_message(const char *utf8) {
    std::wstring text;
    int size = MultiByteToWideChar(CP_UTF8, 0, utf8, -1, nullptr, 0);
    if (size > 1) {
        text.resize(size);
        if (MultiByteToWideChar(CP_UTF8, 0, utf8, -1, &text[0], size) == size) text.resize(size - 1);
        else text.clear();
    }
    if (text.empty()) text = L"The application stopped because of an unexpected error.";
    MessageBoxW(nullptr, text.c_str(), L"Video Editor", MB_OK | MB_ICONERROR | MB_SETFOREGROUND);
}
extern "C" uintptr_t signal_create() { return (uintptr_t)CreateEventW(nullptr, FALSE, FALSE, nullptr); }
extern "C" int signal_set(uintptr_t signal) { return SetEvent((HANDLE)signal); }
extern "C" int signal_wait(uintptr_t signal, unsigned timeout_ms) { return (int)WaitForSingleObject((HANDLE)signal, timeout_ms); }
extern "C" int signal_close(uintptr_t signal) { return CloseHandle((HANDLE)signal); }

#ifdef VIDEO_EDITOR_NATIVE_TESTS
extern "C" void host_test_fail(const char *operation, uint32_t result) {
    snprintf(test_failure, sizeof(test_failure), "%s", operation);
    test_result = static_cast<HRESULT>(result);
}
extern "C" unsigned host_test_resources() {
    return (device ? 1 : 0) | (immediate ? 2 : 0) | (swapchain ? 4 : 0) |
           (backbuffer ? 8 : 0) | (texture ? 16 : 0) | (view ? 32 : 0) | (window ? 64 : 0);
}
extern "C" int host_test_multithread_protected() {
    return device && immediate && SUCCEEDED(multithread_protection(false));
}
extern "C" void host_test_render_counts(uint64_t *frames, uint64_t *presents) {
    *frames = test_frames.load();
    *presents = test_presents.load();
}
extern "C" int host_test_cloak_hook_active() {
    return cloak_hook != nullptr;
}
extern "C" uint32_t host_test_set_cloak(uintptr_t hwnd, int cloak) {
    BOOL value = cloak ? TRUE : FALSE;
    return DwmSetWindowAttribute((HWND)hwnd, DWMWA_CLOAK, &value, sizeof(value));
}
extern "C" void host_test_end_window(uintptr_t hwnd) {
    PostMessageW((HWND)hwnd, WM_DESTROY, 0, 0);
}
#endif
