#include "native_windows.h"
#include <windows.h>
#include <d3d11.h>
#include <atomic>
#include <stdio.h>
#include <new>
#include "mpv/client.h"
#include "mpv/render_d3d11.h"

struct video_client {
    HMODULE library = nullptr;
    mpv_handle *handle = nullptr;
    HANDLE signal = nullptr;
    std::atomic<unsigned> renderers{0};
#define API(name) decltype(&name) name##_fn = nullptr
    API(mpv_create); API(mpv_client_api_version); API(mpv_set_option_string);
    API(mpv_initialize); API(mpv_set_wakeup_callback); API(mpv_command_async);
    API(mpv_wait_event); API(mpv_get_property); API(mpv_get_property_string);
    API(mpv_free); API(mpv_terminate_destroy); API(mpv_error_string); API(mpv_observe_property);
    API(mpv_render_context_create); API(mpv_render_context_set_update_callback);
    API(mpv_render_context_free); API(mpv_render_context_update);
    API(mpv_render_context_render); API(mpv_render_context_report_swap);
#undef API
};
struct video_renderer {
    video_client *client;
    mpv_render_context *context = nullptr;
    ID3D11DeviceContext *immediate = nullptr;
    HWND window;
    std::atomic<bool> wake_pending{false};
};
static void client_wake(void *data) { SetEvent((HANDLE)data); }
static void render_wake(void *data) {
    auto r=(video_renderer*)data;
    if (!r->wake_pending.exchange(true) && !PostMessageW(r->window,WM_APP+1,0,0)) r->wake_pending.store(false);
}
extern "C" void video_error(video_client *c,int code,char *error,int capacity) {
    snprintf(error,capacity,"libmpv: %s",c->mpv_error_string_fn(code));
}
extern "C" int video_client_close(video_client *c) {
    if (!c) return 0;
    if (c->renderers.load()) return -1;
    if (c->handle) {
        c->mpv_set_wakeup_callback_fn(c->handle,nullptr,nullptr);
        c->mpv_terminate_destroy_fn(c->handle);
    }
    if (c->signal) CloseHandle(c->signal);
    if (c->library) FreeLibrary(c->library);
    delete c;
    return 0;
}
extern "C" video_client *video_client_open(const char *path,char *error,int capacity) {
    auto c=new(std::nothrow) video_client;
    if (!c) { snprintf(error,capacity,"Cannot allocate libmpv client"); return nullptr; }
    wchar_t wide[32768];
    if (!MultiByteToWideChar(CP_UTF8,MB_ERR_INVALID_CHARS,path,-1,wide,32768)) {
        snprintf(error,capacity,"Invalid libmpv DLL path"); delete c; return nullptr;
    }
    c->library=LoadLibraryExW(wide,nullptr,LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|LOAD_LIBRARY_SEARCH_SYSTEM32);
    if (!c->library) {
        snprintf(error,capacity,"Cannot load libmpv-2.dll (Win32 %lu). Check the DLL path and its dependencies.",GetLastError());
        delete c; return nullptr;
    }
#define LOAD(name) c->name##_fn=(decltype(c->name##_fn))GetProcAddress(c->library,#name); if (!c->name##_fn) {snprintf(error,capacity,"Missing libmpv symbol: %s",#name);video_client_close(c);return nullptr;}
    LOAD(mpv_create); LOAD(mpv_client_api_version); LOAD(mpv_set_option_string);
    LOAD(mpv_initialize); LOAD(mpv_set_wakeup_callback); LOAD(mpv_command_async);
    LOAD(mpv_wait_event); LOAD(mpv_get_property); LOAD(mpv_get_property_string);
    LOAD(mpv_free); LOAD(mpv_terminate_destroy); LOAD(mpv_error_string); LOAD(mpv_observe_property);
    LOAD(mpv_render_context_create); LOAD(mpv_render_context_set_update_callback);
    LOAD(mpv_render_context_free); LOAD(mpv_render_context_update);
    LOAD(mpv_render_context_render); LOAD(mpv_render_context_report_swap);
#undef LOAD
    unsigned long version=c->mpv_client_api_version_fn();
    if ((version>>16)!=2 || version<MPV_CLIENT_API_VERSION) {
        snprintf(error,capacity,"Incompatible libmpv client ABI: 0x%lx",version);video_client_close(c);return nullptr;
    }
    c->signal=CreateEventW(nullptr,FALSE,FALSE,nullptr);
    c->handle=c->mpv_create_fn();
    if (!c->signal || !c->handle) {
        snprintf(error,capacity,"Cannot create libmpv player or wake event");video_client_close(c);return nullptr;
    }
    return c;
}
extern "C" int video_option(video_client *c,const char *name,const char *value) {return c->mpv_set_option_string_fn(c->handle,name,value);}
extern "C" int video_initialize(video_client *c) {
    int result=c->mpv_initialize_fn(c->handle);
    if (result<0) return result;
    c->mpv_set_wakeup_callback_fn(c->handle,client_wake,c->signal);
    const char *properties[]={"idle-active","vo-configured","pause","video-params","video-dec-params","hwdec-current","frame-drop-count","decoder-frame-drop-count"};
    for (unsigned i=0;i<sizeof(properties)/sizeof(properties[0]);++i) {
        result=c->mpv_observe_property_fn(c->handle,i+1,properties[i],MPV_FORMAT_NONE);
        if (result<0) return result;
    }
    return 0;
}
extern "C" int video_command(video_client *c,const char *a,const char *b,const char *d) {
    const char *args[]={a,b,d,nullptr};
    return c->mpv_command_async_fn(c->handle,0,args);
}
extern "C" void video_signal(video_client *c) {SetEvent(c->signal);}
extern "C" int video_wait(video_client *c,unsigned milliseconds) {return (int)WaitForSingleObject(c->signal,milliseconds);}
extern "C" int video_poll(video_client *c,video_state *s) {
    s->loaded=s->ended=0;
    int changed=0;
    for (;;) {
        auto event=c->mpv_wait_event_fn(c->handle,0);
        if (event->event_id==MPV_EVENT_NONE) break;
        ++changed;
        if (event->error<0) s->error=event->error;
        if (event->event_id==MPV_EVENT_FILE_LOADED) s->loaded=1;
        if (event->event_id==MPV_EVENT_END_FILE) {
            auto end=(mpv_event_end_file*)event->data;
            s->ended=1;
            if (end->error<0) s->error=end->error;
        }
    }
    if (!changed) return 0;
    c->mpv_get_property_fn(c->handle,"idle-active",MPV_FORMAT_FLAG,&s->idle);
    c->mpv_get_property_fn(c->handle,"vo-configured",MPV_FORMAT_FLAG,&s->video);
    c->mpv_get_property_fn(c->handle,"pause",MPV_FORMAT_FLAG,&s->paused);
    s->width=s->height=s->rotation=0; s->aspect=0;
    c->mpv_get_property_fn(c->handle,"video-params/w",MPV_FORMAT_INT64,&s->width);
    c->mpv_get_property_fn(c->handle,"video-params/h",MPV_FORMAT_INT64,&s->height);
    // video-params reflects video-rotate=no; the Go projection needs source metadata.
    c->mpv_get_property_fn(c->handle,"video-dec-params/rotate",MPV_FORMAT_INT64,&s->rotation);
    c->mpv_get_property_fn(c->handle,"video-params/aspect",MPV_FORMAT_DOUBLE,&s->aspect);
    c->mpv_get_property_fn(c->handle,"frame-drop-count",MPV_FORMAT_INT64,&s->drops);
    c->mpv_get_property_fn(c->handle,"decoder-frame-drop-count",MPV_FORMAT_INT64,&s->decoder_drops);
    char *decoder=c->mpv_get_property_string_fn(c->handle,"hwdec-current");
    snprintf(s->decoder,sizeof(s->decoder),"%s",decoder?decoder:"");
    if (decoder) c->mpv_free_fn(decoder);
    return changed;
}
extern "C" video_renderer *video_renderer_open(video_client *c,uintptr_t device,uintptr_t window,char *error,int capacity) {
    auto r=new(std::nothrow) video_renderer;
    if (!r) {snprintf(error,capacity,"Cannot allocate mpv renderer");return nullptr;}
    r->client=c; r->window=(HWND)window;
    ((ID3D11Device*)device)->GetImmediateContext(&r->immediate);
    r->immediate->ClearState();
    mpv_d3d11_init_params init={(void*)device}; int advanced=1;
    mpv_render_param params[]={{MPV_RENDER_PARAM_API_TYPE,(void*)MPV_RENDER_API_TYPE_D3D11},
        {MPV_RENDER_PARAM_D3D11_INIT_PARAMS,&init},{MPV_RENDER_PARAM_ADVANCED_CONTROL,&advanced},{MPV_RENDER_PARAM_INVALID,nullptr}};
    int result=c->mpv_render_context_create_fn(&r->context,c->handle,params);
    if (result<0) {video_error(c,result,error,capacity);r->immediate->Release();delete r;return nullptr;}
    c->renderers.fetch_add(1);
    c->mpv_render_context_set_update_callback_fn(r->context,render_wake,r);
    return r;
}
extern "C" int video_render(video_renderer *r,uintptr_t target,int force,int skip) {
    r->wake_pending.store(false);
    auto c=r->client;
    bool frame=(c->mpv_render_context_update_fn(r->context)&MPV_RENDER_UPDATE_FRAME)!=0;
    if (!frame && (!force || skip)) return 0;
    r->immediate->ClearState();
    mpv_d3d11_fbo fbo={(void*)target}; int yes=1,no=0;
    mpv_render_param draw[]={{MPV_RENDER_PARAM_D3D11_FBO,&fbo},{MPV_RENDER_PARAM_INVALID,nullptr}};
    mpv_render_param discard[]={{MPV_RENDER_PARAM_SKIP_RENDERING,&yes},{MPV_RENDER_PARAM_BLOCK_FOR_TARGET_TIME,&no},{MPV_RENDER_PARAM_INVALID,nullptr}};
    int result=c->mpv_render_context_render_fn(r->context,skip?discard:draw);
    return result<0?result:1;
}
extern "C" void video_swap(video_renderer *r) {r->client->mpv_render_context_report_swap_fn(r->context);}
extern "C" void video_renderer_close(video_renderer *r) {
    auto c=r->client;
    c->mpv_render_context_set_update_callback_fn(r->context,nullptr,nullptr);
    r->immediate->ClearState();
    c->mpv_render_context_free_fn(r->context);
    r->immediate->Release();
    c->renderers.fetch_sub(1);
    delete r;
}
