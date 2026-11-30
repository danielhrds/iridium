//go:build native_smoke

#include "native_windows.h"
#include "smoke_windows.h"
#include <windows.h>
#include <shellapi.h>
#include <shlobj.h>
#include <d3d11.h>
#include <stdio.h>
#include <string.h>
#include "mpv/client.h"
#include "mpv/render_d3d11.h"
#include "imgui_impl_win32.h"
#include "imgui_internal.h"

extern "C" int smoke_preview_bounds(float bounds[8]) {
    ImGuiWindow *parent=ImGui::FindWindowByName("Viewer###viewer_window");
    if (!parent) parent=ImGui::FindWindowByName("Preview");
    if (!parent) return 0;
    ImGuiID child=parent->GetID("##video image");
    for (ImGuiWindow *window : parent->DC.ChildWindows) {
        if (window->ChildId != child || !window->Active) continue;
        bounds[0]=window->DC.CursorStartPos.x; bounds[1]=window->DC.CursorStartPos.y;
        bounds[2]=window->WorkRect.Max.x; bounds[3]=window->WorkRect.Max.y;
        bounds[4]=window->InnerClipRect.Min.x; bounds[5]=window->InnerClipRect.Min.y;
        bounds[6]=window->InnerClipRect.Max.x; bounds[7]=window->InnerClipRect.Max.y;
        return 1;
    }
    return 0;
}

extern "C" void smoke_dpi(unsigned dpi) {
    HWND window=(HWND)host_window_handle();
    RECT bounds; GetWindowRect(window, &bounds);
    SendMessageW(window, WM_DPICHANGED, MAKELONG(dpi, dpi), (LPARAM)&bounds);
}
extern "C" void smoke_mouse(int x, int y, int down) {
    HWND window=(HWND)host_window_handle();
    SendMessageW(window, WM_MOUSEMOVE, down == 1 ? MK_LBUTTON : 0, MAKELPARAM(x, y));
    if (down >= 0) SendMessageW(window, down ? WM_LBUTTONDOWN : WM_LBUTTONUP, down ? MK_LBUTTON : 0, MAKELPARAM(x, y));
}
extern "C" int smoke_has_capture() { return GetCapture() == (HWND)host_window_handle(); }
extern "C" int smoke_lose_capture() {
    // Releasing capture delivers the same WM_CAPTURECHANGED as another window taking it,
    // without requiring this test window to be in the foreground.
    HWND owner=(HWND)host_window_handle();
    if (GetCapture() != owner) return 0;
    ReleaseCapture();
    return GetCapture() != owner;
}
namespace {
struct monitor_list { smoke_monitor *items; int capacity, count; };
BOOL CALLBACK read_monitor(HMONITOR monitor, HDC, LPRECT bounds, LPARAM data) {
    auto list=(monitor_list *)data;
    if (list->count < list->capacity) {
        list->items[list->count]={bounds->left, bounds->top, bounds->right, bounds->bottom, ImGui_ImplWin32_GetDpiScaleForMonitor(monitor)};
    }
    ++list->count;
    return TRUE;
}
}
extern "C" int smoke_monitors(smoke_monitor *monitors, int capacity) {
    monitor_list list={monitors, capacity, 0};
    return EnumDisplayMonitors(nullptr, nullptr, read_monitor, (LPARAM)&list) ? list.count : 0;
}
extern "C" int smoke_place_window(int x, int y, int width, int height) {
    HWND window=(HWND)host_window_handle();
    RECT bounds={x, y, x+width, y+height};
    return SetWindowPos(window, nullptr, x, y, width, height, SWP_NOZORDER|SWP_NOACTIVATE) &&
        MonitorFromWindow(window, MONITOR_DEFAULTTONEAREST) == MonitorFromRect(&bounds, MONITOR_DEFAULTTONEAREST);
}

// Focus changes are delivered as messages instead of taking Windows focus, so
// tests do not depend on, or interfere with, what the user is doing.
extern "C" int smoke_focus(int focused) {
    HWND owner=(HWND)host_window_handle();
    if (!owner) return 0;
    SendMessageW(owner, focused ? WM_SETFOCUS : WM_KILLFOCUS, 0, 0);
    return host_focused() == focused;
}

extern "C" int smoke_drop(const char *first, const char *second) {
    wchar_t paths[65536] = {};
    int count = MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, first, -1, paths, 32768);
    if (!count) return 0;
    if (second) {
        int extra = MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, second, -1, paths + count, 32768);
        if (!extra) return 0;
        count += extra;
    }
    SIZE_T bytes = sizeof(DROPFILES) + (count + 1) * sizeof(wchar_t);
    HGLOBAL memory = GlobalAlloc(GMEM_MOVEABLE | GMEM_ZEROINIT, bytes);
    if (!memory) return 0;
    auto drop = (DROPFILES *)GlobalLock(memory);
    if (!drop) { GlobalFree(memory); return 0; }
    drop->pFiles = sizeof(DROPFILES); drop->fWide = TRUE;
    memcpy((char *)drop + sizeof(DROPFILES), paths, (count + 1) * sizeof(wchar_t));
    GlobalUnlock(memory);
    SendMessageW((HWND)host_window_handle(), WM_DROPFILES, (WPARAM)memory, 0);
    return 1;
}

namespace {
HMODULE library;
mpv_render_context *renderer;
thread_local char error_text[256];
#define API(name) decltype(&name) name##_fn
API(mpv_create); API(mpv_client_api_version); API(mpv_set_option_string);
API(mpv_initialize); API(mpv_set_wakeup_callback); API(mpv_command_async);
API(mpv_wait_event); API(mpv_get_property); API(mpv_get_property_string);
API(mpv_free); API(mpv_terminate_destroy); API(mpv_error_string);
API(mpv_observe_property);
API(mpv_render_context_create); API(mpv_render_context_set_update_callback);
API(mpv_render_context_free); API(mpv_render_context_update);
API(mpv_render_context_render); API(mpv_render_context_report_swap);
int check(int code) {
    if (code < 0) snprintf(error_text,sizeof(error_text),"libmpv: %s",mpv_error_string_fn(code));
    return code;
}
void string_property(mpv_handle *p,const char *name,char *destination,size_t capacity) {
    char *text = mpv_get_property_string_fn(p,name);
    snprintf(destination,capacity,"%s",text ? text : "");
    if (text) mpv_free_fn(text);
}
void client_wake(void *signal) { signal_set((uintptr_t)signal); }
void render_wake(void *) { host_wake(); }
}
extern "C" const char *smoke_error() { return error_text; }
extern "C" int smoke_load(const char *path) {
    wchar_t wide[32768];
    if (!MultiByteToWideChar(CP_UTF8,MB_ERR_INVALID_CHARS,path,-1,wide,32768)) return 0;
    library = LoadLibraryExW(wide,nullptr,LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR | LOAD_LIBRARY_SEARCH_SYSTEM32);
    if (!library) {
        snprintf(error_text,sizeof(error_text),"Cannot load libmpv from the absolute path supplied in VIDEO_EDITOR_MPV_DLL (Win32 %lu). Check the pinned DLL and its dependencies.",GetLastError());
        return 0;
    }
#define LOAD(name) name##_fn = (decltype(name##_fn))GetProcAddress(library,#name); if (!name##_fn) { snprintf(error_text,sizeof(error_text),"Missing libmpv symbol: %s",#name); return 0; }
    LOAD(mpv_create); LOAD(mpv_client_api_version); LOAD(mpv_set_option_string);
    LOAD(mpv_initialize); LOAD(mpv_set_wakeup_callback); LOAD(mpv_command_async);
    LOAD(mpv_wait_event); LOAD(mpv_get_property); LOAD(mpv_get_property_string);
    LOAD(mpv_free); LOAD(mpv_terminate_destroy); LOAD(mpv_error_string);
    LOAD(mpv_observe_property);
    LOAD(mpv_render_context_create); LOAD(mpv_render_context_set_update_callback);
    LOAD(mpv_render_context_free); LOAD(mpv_render_context_update);
    LOAD(mpv_render_context_render); LOAD(mpv_render_context_report_swap);
    if (mpv_client_api_version_fn() < MPV_CLIENT_API_VERSION || (mpv_client_api_version_fn() >> 16) != 2) {
        snprintf(error_text,sizeof(error_text),"Incompatible libmpv client ABI"); return 0;
    }
    return 1;
}
extern "C" void smoke_library_close() { if (library) { FreeLibrary(library); library=nullptr; } }
extern "C" void *smoke_player_create() { return mpv_create_fn(); }
extern "C" int smoke_option(void *p,const char *name,const char *value) { return check(mpv_set_option_string_fn((mpv_handle*)p,name,value)); }
extern "C" int smoke_initialize(void *p,uintptr_t signal) {
    int result=check(mpv_initialize_fn((mpv_handle*)p));
    if (result >= 0) {
        mpv_set_wakeup_callback_fn((mpv_handle*)p,client_wake,(void*)signal);
        const char *properties[]={"idle-active","vo-configured","pause","video-params/w","video-params/h","hwdec-current","frame-drop-count","decoder-frame-drop-count"};
        for (unsigned i=0;i<sizeof(properties)/sizeof(properties[0]);++i) {
            result=check(mpv_observe_property_fn((mpv_handle*)p,i+1,properties[i],MPV_FORMAT_NONE));
            if (result < 0) break;
        }
    }
    return result;
}
extern "C" void smoke_player_destroy(void *p) {
    mpv_set_wakeup_callback_fn((mpv_handle*)p,nullptr,nullptr);
    mpv_terminate_destroy_fn((mpv_handle*)p);
}
extern "C" int smoke_command(void *p,const char *name,const char *value) {
    const char *load[] = {"loadfile",value,"replace",nullptr};
    const char *pause[] = {"set","pause",value,nullptr};
    const char *stop[] = {"stop",nullptr};
    return check(mpv_command_async_fn((mpv_handle*)p,0,strcmp(name,"load")==0 ? load : strcmp(name,"pause")==0 ? pause : stop));
}
extern "C" int smoke_poll(void *player,smoke_state *s) {
    auto p=(mpv_handle*)player;
    int changed=0;
    while (auto event=mpv_wait_event_fn(p,0)) {
        if (event->event_id == MPV_EVENT_NONE) break;
        changed++;
        if (event->error < 0) s->error=event->error;
        if (event->event_id == MPV_EVENT_END_FILE) {
            auto ending=(mpv_event_end_file*)event->data;
            if (ending->error < 0) s->error=ending->error;
        }
    }
    mpv_get_property_fn(p,"idle-active",MPV_FORMAT_FLAG,&s->idle);
    mpv_get_property_fn(p,"vo-configured",MPV_FORMAT_FLAG,&s->vo);
    mpv_get_property_fn(p,"pause",MPV_FORMAT_FLAG,&s->paused);
    int64_t w=0,h=0;
    mpv_get_property_fn(p,"video-params/w",MPV_FORMAT_INT64,&w);
    mpv_get_property_fn(p,"video-params/h",MPV_FORMAT_INT64,&h);
    s->width=(int)w; s->height=(int)h;
    mpv_get_property_fn(p,"frame-drop-count",MPV_FORMAT_INT64,&s->drops);
    mpv_get_property_fn(p,"decoder-frame-drop-count",MPV_FORMAT_INT64,&s->decoder_drops);
    string_property(p,"hwdec-current",s->decoder,sizeof(s->decoder));
    string_property(p,"mpv-version",s->version,sizeof(s->version));
    if (s->error < 0) check(s->error);
    return changed;
}
extern "C" int smoke_attach(void *p) {
    mpv_d3d11_init_params init={host_device()};
    int advanced=1;
    mpv_render_param params[]={{MPV_RENDER_PARAM_API_TYPE,(void*)MPV_RENDER_API_TYPE_D3D11},
        {MPV_RENDER_PARAM_D3D11_INIT_PARAMS,&init},{MPV_RENDER_PARAM_ADVANCED_CONTROL,&advanced},{MPV_RENDER_PARAM_INVALID,nullptr}};
    host_clear_state();
    int result=check(mpv_render_context_create_fn(&renderer,(mpv_handle*)p,params));
    if (result >= 0) mpv_render_context_set_update_callback_fn(renderer,render_wake,nullptr);
    return result;
}
extern "C" void smoke_detach() {
    if (!renderer) return;
    mpv_render_context_set_update_callback_fn(renderer,nullptr,nullptr);
    host_clear_state(); mpv_render_context_free_fn(renderer); renderer=nullptr;
}
extern "C" int smoke_render(int discard) {
    if (!renderer || !(mpv_render_context_update_fn(renderer) & MPV_RENDER_UPDATE_FRAME)) return 0;
    mpv_d3d11_fbo target={host_video_texture()};
    int skip=1,block=0;
    mpv_render_param draw[]={{MPV_RENDER_PARAM_D3D11_FBO,&target},{MPV_RENDER_PARAM_INVALID,nullptr}};
    mpv_render_param ignored[]={{MPV_RENDER_PARAM_SKIP_RENDERING,&skip},{MPV_RENDER_PARAM_BLOCK_FOR_TARGET_TIME,&block},{MPV_RENDER_PARAM_INVALID,nullptr}};
    host_clear_state();
    return check(mpv_render_context_render_fn(renderer,discard ? ignored : draw)) < 0 ? -1 : 1;
}
extern "C" void smoke_report_swap() { if (renderer) mpv_render_context_report_swap_fn(renderer); }
extern "C" void smoke_window(int action,int width,int height) {
    HWND window=(HWND)host_window_handle();
    if (action==0) SetWindowPos(window,nullptr,0,0,width,height,SWP_NOMOVE|SWP_NOZORDER|SWP_NOACTIVATE);
    // Window state changes never activate the window or the desktop behind it.
    static RECT before_fill; static bool filled;
    if (action==1) ShowWindow(window,SW_SHOWMINNOACTIVE);
    if (action==2) {
        ShowWindow(window,SW_SHOWNOACTIVATE);
        if (filled) SetWindowPos(window,nullptr,before_fill.left,before_fill.top,before_fill.right-before_fill.left,before_fill.bottom-before_fill.top,SWP_NOZORDER|SWP_NOACTIVATE);
        filled=false;
    }
    if (action==3) PostMessageW(window,WM_CLOSE,0,0);
    if (action==4) SendMessageW(window,WM_ENTERSIZEMOVE,0,0);
    if (action==5) SendMessageW(window,WM_EXITSIZEMOVE,0,0);
    if (action==6) {
        if (!filled) filled=GetWindowRect(window,&before_fill);
        MONITORINFO monitor={sizeof(monitor)};
        GetMonitorInfoW(MonitorFromWindow(window,MONITOR_DEFAULTTONEAREST),&monitor);
        const RECT &area=monitor.rcWork;
        SetWindowPos(window,nullptr,area.left,area.top,area.right-area.left,area.bottom-area.top,SWP_NOZORDER|SWP_NOACTIVATE);
    }
    // Ends the host without the close confirmation, like a destroyed window.
    if (action==7) PostMessageW(window,WM_DESTROY,0,0);
}
extern "C" int smoke_pixels(int video, const smoke_point *points, uint32_t *pixels, int count) {
    if (count <= 0) return 0;
    memset(pixels, 0, count*sizeof(*pixels));
    auto device=(ID3D11Device*)host_device();
    ID3D11DeviceContext *context=nullptr; device->GetImmediateContext(&context);
    ID3D11Texture2D *source=nullptr;
    if (video) {
        source=(ID3D11Texture2D*)host_video_texture();
        if (source) source->AddRef();
    } else {
        ID3D11RenderTargetView *view=nullptr; context->OMGetRenderTargets(1,&view,nullptr);
        if (view) {
            ID3D11Resource *resource=nullptr; view->GetResource(&resource); view->Release();
            resource->QueryInterface(__uuidof(ID3D11Texture2D),(void**)&source); resource->Release();
        }
    }
    if (!source) { context->Release(); return 0; }
    D3D11_TEXTURE2D_DESC desc; source->GetDesc(&desc);
    desc.Usage=D3D11_USAGE_STAGING; desc.BindFlags=0; desc.CPUAccessFlags=D3D11_CPU_ACCESS_READ;
    ID3D11Texture2D *staging=nullptr;
    int copied=0;
    if (SUCCEEDED(device->CreateTexture2D(&desc,nullptr,&staging))) {
        context->CopyResource(staging,source);
        D3D11_MAPPED_SUBRESOURCE mapped;
        if (SUCCEEDED(context->Map(staging,0,D3D11_MAP_READ,0,&mapped))) {
            for (int i=0; i<count; ++i) {
                int x=points[i].x, y=points[i].y;
                if (x>=0 && y>=0 && (UINT)x<desc.Width && (UINT)y<desc.Height)
                    memcpy(&pixels[i],(char*)mapped.pData+y*mapped.RowPitch+x*4,4);
            }
            context->Unmap(staging,0);
            copied=1;
        }
        staging->Release();
    }
    source->Release(); context->Release(); return copied;
}
extern "C" uint32_t smoke_pixel(int x,int y) {
    smoke_point point={x,y}; uint32_t pixel=0;
    smoke_pixels(0, &point, &pixel, 1);
    return pixel;
}
extern "C" int smoke_capture_backbuffer(unsigned char *rgba, int capacity_bytes, int *out_w, int *out_h) {
    auto device=(ID3D11Device*)host_device();
    if (!device) return 0;
    ID3D11DeviceContext *context=nullptr; device->GetImmediateContext(&context);
    ID3D11Texture2D *source=nullptr;
    ID3D11RenderTargetView *view=nullptr; context->OMGetRenderTargets(1,&view,nullptr);
    if (view) {
        ID3D11Resource *resource=nullptr; view->GetResource(&resource); view->Release();
        resource->QueryInterface(__uuidof(ID3D11Texture2D),(void**)&source); resource->Release();
    }
    if (!source) { context->Release(); return 0; }
    D3D11_TEXTURE2D_DESC desc; source->GetDesc(&desc);
    if (out_w) *out_w=(int)desc.Width;
    if (out_h) *out_h=(int)desc.Height;
    int need=(int)(desc.Width*desc.Height*4);
    if (!rgba || capacity_bytes < need) { source->Release(); context->Release(); return need; }
    desc.Usage=D3D11_USAGE_STAGING; desc.BindFlags=0; desc.CPUAccessFlags=D3D11_CPU_ACCESS_READ;
    ID3D11Texture2D *staging=nullptr;
    int ok=0;
    if (SUCCEEDED(device->CreateTexture2D(&desc,nullptr,&staging))) {
        context->CopyResource(staging,source);
        D3D11_MAPPED_SUBRESOURCE mapped;
        if (SUCCEEDED(context->Map(staging,0,D3D11_MAP_READ,0,&mapped))) {
            for (UINT y=0; y<desc.Height; ++y) {
                memcpy(rgba + y*desc.Width*4, (const char*)mapped.pData + y*mapped.RowPitch, desc.Width*4);
            }
            context->Unmap(staging,0);
            ok=1;
        }
        staging->Release();
    }
    source->Release(); context->Release();
    return ok;
}
