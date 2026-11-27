#include "native_windows.h"
#include <windows.h>
#include <d3d11.h>
#include <atomic>
#include <chrono>
#include <stdio.h>
#include <new>
#include "mpv/client.h"
#include "mpv/render_d3d11.h"
#ifdef VIDEO_EDITOR_BASELINE
#include "baseline_windows.h"
#include <string.h>
#include <initializer_list>
namespace {
struct baseline_counter {
    int64_t previous=0;
    std::atomic<uint64_t> increments{0}, resets{0};
    void observe(int64_t value) {
        if (value<previous) { ++resets; increments.fetch_add(value); }
        else increments.fetch_add(value-previous);
        previous=value;
    }
};
baseline_counter baseline_video_drops, baseline_decoder_drops;
std::atomic<uint64_t> baseline_renders, baseline_skipped, baseline_restarts;
std::atomic<uint64_t> baseline_seek_id, baseline_seek_sent, baseline_seek_started, baseline_seek_restart;
std::atomic<bool> baseline_audio_active;
constexpr uint64_t baseline_audio_property = 14;
constexpr uint64_t drift_rate_property = 16;
}
#endif
namespace {
constexpr uint64_t audio_pts_property = 15;
uint64_t monotonic_now() {
    return std::chrono::duration_cast<std::chrono::nanoseconds>(std::chrono::steady_clock::now().time_since_epoch()).count();
}
}
#ifdef VIDEO_EDITOR_BASELINE
extern "C" uint64_t video_baseline_now() { return monotonic_now(); }
extern "C" void video_baseline_read(video_baseline_state *s) {
    *s={baseline_renders.load(),baseline_skipped.load(),baseline_restarts.load(),
        baseline_video_drops.increments.load(),baseline_decoder_drops.increments.load(),
        baseline_video_drops.resets.load(),baseline_decoder_drops.resets.load(),
        baseline_seek_id.load(),baseline_seek_sent.load(),baseline_seek_started.load(),baseline_seek_restart.load(),baseline_audio_active.load()};
}
extern "C" int video_baseline_test_counters() {
    baseline_counter counter;
    for (int64_t value : {0,5,2,4,0,1}) counter.observe(value);
    return counter.increments.load()==10 && counter.resets.load()==2;
}
#endif

struct video_client {
    HMODULE library = nullptr;
    mpv_handle *handle = nullptr;
    HANDLE signal = nullptr;
    std::atomic<unsigned> renderers{0};
    bool audio_clock_enabled = false;
#ifdef VIDEO_EDITOR_BASELINE
    bool measure_audio_drift = false;
#endif
#define API(name) decltype(&name) name##_fn = nullptr
    API(mpv_create); API(mpv_client_api_version); API(mpv_set_option_string);
    API(mpv_initialize); API(mpv_set_wakeup_callback); API(mpv_command_async);
    API(mpv_wait_event); API(mpv_get_property);
    API(mpv_terminate_destroy); API(mpv_error_string); API(mpv_observe_property); API(mpv_unobserve_property);
    API(mpv_free_node_contents); API(mpv_set_property_string);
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
#ifdef VIDEO_EDITOR_NATIVE_TESTS
static bool test_render_failure;
extern "C" void video_test_fail_render() { test_render_failure=true; }
#endif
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
extern "C" uintptr_t video_library_open(const char *path,char *error,int capacity) {
    wchar_t wide[32768];
    if (!MultiByteToWideChar(CP_UTF8,MB_ERR_INVALID_CHARS,path,-1,wide,32768)) {
        snprintf(error,capacity,"Invalid libmpv DLL path"); return 0;
    }
    HMODULE library=LoadLibraryExW(wide,nullptr,LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|LOAD_LIBRARY_SEARCH_SYSTEM32);
    if (!library) {
        snprintf(error,capacity,"Cannot load libmpv-2.dll (Win32 %lu). Check the DLL path and its dependencies.",GetLastError());
    }
    return (uintptr_t)library;
}
extern "C" int video_library_close(uintptr_t library) {
    return library && !FreeLibrary((HMODULE)library) ? (int)GetLastError() : 0;
}
extern "C" video_client *video_client_open(const char *path,char *error,int capacity) {
    auto c=new(std::nothrow) video_client;
    if (!c) { snprintf(error,capacity,"Cannot allocate libmpv client"); return nullptr; }
    c->library=(HMODULE)video_library_open(path,error,capacity);
    if (!c->library) { delete c; return nullptr; }
#define LOAD(name) c->name##_fn=(decltype(c->name##_fn))GetProcAddress(c->library,#name); if (!c->name##_fn) {snprintf(error,capacity,"Missing libmpv symbol: %s",#name);video_client_close(c);return nullptr;}
    LOAD(mpv_create); LOAD(mpv_client_api_version); LOAD(mpv_set_option_string);
    LOAD(mpv_initialize); LOAD(mpv_set_wakeup_callback); LOAD(mpv_command_async);
    LOAD(mpv_wait_event); LOAD(mpv_get_property);
    LOAD(mpv_terminate_destroy); LOAD(mpv_error_string); LOAD(mpv_observe_property); LOAD(mpv_unobserve_property);
    LOAD(mpv_free_node_contents); LOAD(mpv_set_property_string);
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
extern "C" int video_initialize(video_client *c, int audio_only) {
#ifdef VIDEO_EDITOR_BASELINE
    wchar_t mixed[2];
    const bool baseline_audio = !audio_only &&
        GetEnvironmentVariableW(L"VIDEO_EDITOR_BASELINE_MIXED", mixed, 2) == 1 && mixed[0] == L'1';
    c->measure_audio_drift = GetEnvironmentVariableW(L"VIDEO_EDITOR_AUDIO_DRIFT_OUTPUT", nullptr, 0) != 0;
    if (c->measure_audio_drift) {
        int result = c->mpv_set_option_string_fn(c->handle, "ao", "wasapi");
        if (result < 0) return result;
    }
#endif
#ifdef VIDEO_EDITOR_NATIVE_TESTS
    wchar_t wide[MAX_PATH];
    DWORD size = GetEnvironmentVariableW(audio_only ? L"VIDEO_EDITOR_TEST_AUDIO_ONLY_PCM" : L"VIDEO_EDITOR_TEST_AUDIO_PCM", wide, MAX_PATH);
    int audio;
#ifdef VIDEO_EDITOR_BASELINE
    if (c->measure_audio_drift) {
        audio = 0;
    } else
#endif
    if (size > 0 && size < MAX_PATH) {
        char file[4 * MAX_PATH];
        if (!WideCharToMultiByte(CP_UTF8, WC_ERR_INVALID_CHARS, wide, -1, file, sizeof(file), nullptr, nullptr))
            return MPV_ERROR_INVALID_PARAMETER;
        audio = c->mpv_set_option_string_fn(c->handle, "ao", "pcm");
        if (audio >= 0) audio = c->mpv_set_option_string_fn(c->handle, "ao-pcm-file", file);
    } else if (audio_only) {
        audio = c->mpv_set_option_string_fn(c->handle, "ao", "null");
    }
#ifdef VIDEO_EDITOR_BASELINE
    else if (baseline_audio) {
        audio = 0;
    }
#endif
    else {
        audio = c->mpv_set_option_string_fn(c->handle, "mute", "yes");
    }
    if (audio < 0) return audio;
#endif
    int result=c->mpv_initialize_fn(c->handle);
    if (result<0) return result;
    c->mpv_set_wakeup_callback_fn(c->handle,client_wake,c->signal);
    const struct { const char *name; mpv_format format; } properties[] = {
        {"idle-active",MPV_FORMAT_FLAG}, {"vo-configured",MPV_FORMAT_FLAG}, {"pause",MPV_FORMAT_FLAG},
        {"video-params",MPV_FORMAT_NONE}, {"video-dec-params",MPV_FORMAT_NONE},
        {"hwdec-current",MPV_FORMAT_STRING}, {"frame-drop-count",MPV_FORMAT_INT64}, {"decoder-frame-drop-count",MPV_FORMAT_INT64},
        {"time-pos",MPV_FORMAT_DOUBLE}, {"duration",MPV_FORMAT_DOUBLE}, {"seekable",MPV_FORMAT_FLAG},
        {"seeking",MPV_FORMAT_FLAG}, {"eof-reached",MPV_FORMAT_FLAG}
    };
    for (unsigned i=0;i<sizeof(properties)/sizeof(properties[0]);++i) {
        result=c->mpv_observe_property_fn(c->handle,i+1,properties[i].name,properties[i].format);
        if (result<0) return result;
    }
#ifdef VIDEO_EDITOR_BASELINE
    if (c->measure_audio_drift) {
        result = video_observe_audio_clock(c, 1);
        if (result < 0) return result;
        result = c->mpv_observe_property_fn(c->handle, drift_rate_property, "audio-out-params/samplerate", MPV_FORMAT_INT64);
        if (result < 0) return result;
        return c->mpv_observe_property_fn(c->handle, baseline_audio_property, "current-ao", MPV_FORMAT_STRING);
    } else
    if (baseline_audio)
        return c->mpv_observe_property_fn(c->handle,baseline_audio_property,"current-ao",MPV_FORMAT_STRING);
#endif
    return 0;
}
extern "C" int video_observe_audio_clock(video_client *c, int enabled) {
    bool want = enabled != 0;
#ifdef VIDEO_EDITOR_BASELINE
    want = want || c->measure_audio_drift;
#endif
    if (want == c->audio_clock_enabled) return 0;
    int result = want ? c->mpv_observe_property_fn(c->handle, audio_pts_property, "audio-pts", MPV_FORMAT_DOUBLE)
                      : c->mpv_unobserve_property_fn(c->handle, audio_pts_property);
    if (result >= 0) c->audio_clock_enabled = want;
    return result;
}
extern "C" int video_command(video_client *c,uint64_t request,const char *a,const char *b,const char *d) {
    const char *args[]={a,b,d,nullptr};
#ifdef VIDEO_EDITOR_BASELINE
    if (request && !strcmp(a,"seek")) {
        baseline_seek_started.store(0); baseline_seek_restart.store(0);
        baseline_seek_sent.store(monotonic_now()); baseline_seek_id.store(request);
    }
#endif
    return c->mpv_command_async_fn(c->handle,request,args);
}
extern "C" int video_set_property(video_client *c, const char *name, const char *value) {
    return c->mpv_set_property_string_fn(c->handle, name, value);
}

extern "C" int video_output_volume(video_client *c, double *volume) {
    return c->mpv_get_property_fn(c->handle, "volume", MPV_FORMAT_DOUBLE, volume);
}

extern "C" int video_float_audio_output(video_client *c) {
    mpv_node format = {};
    if (c->mpv_get_property_fn(c->handle, "audio-out-params/format", MPV_FORMAT_NODE, &format) < 0)
        return 0;
    bool floating = format.format == MPV_FORMAT_STRING &&
        (!strcmp(format.u.string, "float") || !strcmp(format.u.string, "floatp") ||
         !strcmp(format.u.string, "double") || !strcmp(format.u.string, "doublep"));
    c->mpv_free_node_contents_fn(&format);
    return floating;
}

extern "C" int video_audio_tracks(video_client *c, video_audio_track *tracks, int capacity) {
    mpv_node node = {};
    int result = c->mpv_get_property_fn(c->handle, "track-list", MPV_FORMAT_NODE, &node);
    if (result < 0) return result;
    int count = 0;
    if (node.format == MPV_FORMAT_NODE_ARRAY) {
        for (int i = 0; i < node.u.list->num; ++i) {
            const mpv_node &item = node.u.list->values[i];
            if (item.format != MPV_FORMAT_NODE_MAP) continue;
            video_audio_track track = {-1, -1, 0};
            bool audio = false;
            for (int j = 0; j < item.u.list->num; ++j) {
                const char *key = item.u.list->keys[j];
                const mpv_node &value = item.u.list->values[j];
                if (!strcmp(key, "type") && value.format == MPV_FORMAT_STRING) audio = !strcmp(value.u.string, "audio");
                if (!strcmp(key, "ff-index") && value.format == MPV_FORMAT_INT64) track.stream = value.u.int64;
                if (!strcmp(key, "id") && value.format == MPV_FORMAT_INT64) track.id = value.u.int64;
                if (!strcmp(key, "selected") && value.format == MPV_FORMAT_FLAG) track.selected = value.u.flag;
            }
            if (audio && track.id > 0) {
                if (count == capacity) {
                    count = MPV_ERROR_UNSUPPORTED;
                    break;
                }
                tracks[count++] = track;
            }
        }
    }
    c->mpv_free_node_contents_fn(&node);
    return count;
}
extern "C" void video_signal(video_client *c) {SetEvent(c->signal);}
extern "C" int video_wait(video_client *c,unsigned milliseconds) {return (int)WaitForSingleObject(c->signal,milliseconds);}
extern "C" int video_poll(video_client *c,video_state *s,int forward_step) {
    s->loaded=s->ended=0;
    s->audio_updated=s->state_changed=0;
#ifdef VIDEO_EDITOR_BASELINE
    s->clock_enabled=c->measure_audio_drift;
#endif
    int changed=0;
    bool sync_position=false;
    while (changed<VIDEO_EVENT_BATCH_LIMIT) {
        auto event=c->mpv_wait_event_fn(c->handle,0);
        if (event->event_id==MPV_EVENT_NONE) break;
        ++changed;
        if (c->audio_clock_enabled && event->event_id==MPV_EVENT_PROPERTY_CHANGE && event->reply_userdata==audio_pts_property) {
            auto p=static_cast<mpv_event_property *>(event->data);
            bool valid=p->data && p->format==MPV_FORMAT_DOUBLE;
            s->audio_pts=valid ? *static_cast<double *>(p->data) : 0;
            s->audio_received=valid ? monotonic_now() : 0;
            s->audio_updated=1;
            continue;
        }
        s->state_changed=1;
        if (event->event_id==MPV_EVENT_COMMAND_REPLY && event->reply_userdata) {
            if (event->reply_userdata & 1) { s->pause_reply=event->reply_userdata; s->pause_error=event->error; }
            else { s->move_reply=event->reply_userdata; s->move_error=event->error; sync_position=true; }
        } else if (event->error<0) s->error=event->error;
#ifdef VIDEO_EDITOR_BASELINE
        if (event->event_id==MPV_EVENT_SEEK && baseline_seek_id.load()) {
            uint64_t empty=0;
            baseline_seek_started.compare_exchange_strong(empty,monotonic_now());
        }
#endif
        if (c->audio_clock_enabled && event->event_id==MPV_EVENT_SEEK) {
            s->audio_received=0;
            s->audio_updated=1;
        }
        if (event->event_id==MPV_EVENT_PLAYBACK_RESTART) {
            ++s->restart; sync_position=true;
#ifdef VIDEO_EDITOR_BASELINE
            ++baseline_restarts;
            uint64_t empty=0;
            if (baseline_seek_id.load()) baseline_seek_restart.compare_exchange_strong(empty,monotonic_now());
#endif
        }
        if (event->event_id==MPV_EVENT_FILE_LOADED) s->loaded=1;
        if (event->event_id==MPV_EVENT_QUEUE_OVERFLOW) s->error=MPV_ERROR_EVENT_QUEUE_FULL;
        if (event->event_id==MPV_EVENT_END_FILE) {
            auto end=(mpv_event_end_file*)event->data;
            s->ended=1;
            if (end->error<0) s->error=end->error;
        }
        if (event->event_id==MPV_EVENT_PROPERTY_CHANGE) {
            auto p=(mpv_event_property*)event->data;
            bool valid=p->data && p->format!=MPV_FORMAT_NONE;
            int flag=valid && p->format==MPV_FORMAT_FLAG ? *(int*)p->data : 0;
            int64_t integer=valid && p->format==MPV_FORMAT_INT64 ? *(int64_t*)p->data : 0;
#ifdef VIDEO_EDITOR_BASELINE
            if (valid && event->reply_userdata==7) baseline_video_drops.observe(integer);
            if (valid && event->reply_userdata==8) baseline_decoder_drops.observe(integer);
            if (event->reply_userdata==baseline_audio_property) {
                const char *ao = valid && p->format==MPV_FORMAT_STRING ? *(char**)p->data : nullptr;
                if (c->measure_audio_drift) s->clock_wasapi=ao && !strcmp(ao,"wasapi");
                else baseline_audio_active.store(ao && *ao && strcmp(ao,"null") && strcmp(ao,"pcm"));
            }
#endif
            double number=valid && p->format==MPV_FORMAT_DOUBLE ? *(double*)p->data : 0;
#ifdef VIDEO_EDITOR_BASELINE
            if (c->measure_audio_drift) {
                if (event->reply_userdata==9) {
                    s->clock_playback=number;
                    s->clock_playback_at=valid ? monotonic_now() : 0;
                } else if (event->reply_userdata==drift_rate_property) {
                    s->clock_rate=static_cast<int>(integer);
                }
            }
#endif
            switch (event->reply_userdata) {
            case 1: s->idle=flag; break;
            case 2: s->video=flag; break;
            case 3:
                if (c->audio_clock_enabled && s->paused!=flag) {
                    s->audio_received=0;
                    s->audio_updated=1;
                }
                s->paused=flag;
                break;
            case 4:
                s->width=s->height=0; s->aspect=0;
                c->mpv_get_property_fn(c->handle,"video-params/w",MPV_FORMAT_INT64,&s->width);
                c->mpv_get_property_fn(c->handle,"video-params/h",MPV_FORMAT_INT64,&s->height);
                c->mpv_get_property_fn(c->handle,"video-params/aspect",MPV_FORMAT_DOUBLE,&s->aspect);
                break;
            case 5:
                // video-params reflects video-rotate=no; projection needs original metadata.
                s->rotation=0;
                c->mpv_get_property_fn(c->handle,"video-dec-params/rotate",MPV_FORMAT_INT64,&s->rotation);
                break;
            case 6: snprintf(s->decoder,sizeof(s->decoder),"%s",valid ? *(char**)p->data : ""); break;
            case 7: s->drops=integer; break;
            case 8: s->decoder_drops=integer; break;
            case 9: s->position=number; s->position_valid=valid; break;
            case 10: s->duration=number; s->duration_valid=valid; break;
            case 11: s->seekable=flag; break;
            case 12: s->seeking=flag; break;
            case 13: s->eof=flag; break;
            }
        }
    }
    // Let the worker handle stop/cancellation before draining more events.
    if (changed==VIDEO_EVENT_BATCH_LIMIT) SetEvent(c->signal);
    if (!changed) return 0;
    if (sync_position || forward_step) {
        // A forward step can pause again before mpv publishes its new position.
        s->position_valid=c->mpv_get_property_fn(c->handle,"time-pos",MPV_FORMAT_DOUBLE,&s->position)>=0;
        // Flags stay notification-owned: a transient query can mask coalesced pause updates.
    }
    if (s->audio_updated && s->audio_received) s->audio_delivery_ns=monotonic_now()-s->audio_received;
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
extern "C" int video_render(video_renderer *r,uintptr_t target,int force,int skip,int wait_for_target) {
#ifdef VIDEO_EDITOR_NATIVE_TESTS
    if (test_render_failure) { test_render_failure=false; return MPV_ERROR_GENERIC; }
#endif
    r->wake_pending.store(false);
    auto c=r->client;
    bool frame=(c->mpv_render_context_update_fn(r->context)&MPV_RENDER_UPDATE_FRAME)!=0;
    if (!frame && (!force || skip)) return 0;
    r->immediate->ClearState();
    mpv_d3d11_fbo fbo={(void*)target}; int yes=1,no=0;
    mpv_render_param draw[]={{MPV_RENDER_PARAM_D3D11_FBO,&fbo},
        {MPV_RENDER_PARAM_BLOCK_FOR_TARGET_TIME,&wait_for_target},{MPV_RENDER_PARAM_INVALID,nullptr}};
    mpv_render_param discard[]={{MPV_RENDER_PARAM_SKIP_RENDERING,&yes},{MPV_RENDER_PARAM_BLOCK_FOR_TARGET_TIME,&no},{MPV_RENDER_PARAM_INVALID,nullptr}};
    int result=c->mpv_render_context_render_fn(r->context,skip?discard:draw);
#ifdef VIDEO_EDITOR_BASELINE
    if (result>=0) { if (skip) ++baseline_skipped; else ++baseline_renders; }
#endif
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

#ifdef VIDEO_EDITOR_NATIVE_TESTS
namespace {
thread_local int test_events_remaining;
thread_local double test_position;
thread_local bool test_overflow;
static mpv_event *test_wait_event(mpv_handle *, double) {
    thread_local mpv_event event;
    thread_local mpv_event_property property;
    event={};
    if (test_events_remaining-- > 0) {
        property={"time-pos",MPV_FORMAT_DOUBLE,&test_position};
        ++test_position;
        event.event_id=test_overflow?MPV_EVENT_QUEUE_OVERFLOW:MPV_EVENT_PROPERTY_CHANGE;
        event.reply_userdata=9;
        event.data=&property;
    }
    return &event;
}
}
extern "C" int video_test_event_batches(int *maximum, int *wakeups) {
    video_client client;
    client.signal=CreateEventW(nullptr,FALSE,FALSE,nullptr);
    if (!client.signal) return -1;
    client.mpv_wait_event_fn=test_wait_event;
    video_state state={};
    const int expected_limit=VIDEO_EVENT_BATCH_LIMIT, total=expected_limit*3+5;
    test_position=0; test_events_remaining=total; test_overflow=false;
    int result=0;
    while (test_events_remaining>0) {
        int count=video_poll(&client,&state,0);
        if (count>*maximum) *maximum=count;
        if (count<=0 || count>expected_limit) { result=-2; break; }
        if (count==expected_limit) {
            if (WaitForSingleObject(client.signal,0)!=WAIT_OBJECT_0) { result=-3; break; }
            ++*wakeups;
        }
    }
    if (!result && (state.position!=total || WaitForSingleObject(client.signal,0)!=WAIT_TIMEOUT)) result=-4;
    test_events_remaining=1; test_overflow=true;
    video_poll(&client,&state,0);
    if (!result && state.error!=MPV_ERROR_EVENT_QUEUE_FULL) result=-5;
    CloseHandle(client.signal);
    return result;
}
#endif
