#include "native_windows.h"
#include <windows.h>
#include <shobjidl.h>
#include <atomic>
#include <memory>
#include <new>
#include <stdio.h>
#include <stdlib.h>

struct file_picker {
    HWND owner;
    IFileDialog *dialog = nullptr;
    bool save = false;
    bool video_export = false;
    bool folder_picker = false;
    picker_format format = PICKER_MP4;
    project_picker_mode project = {};
    wchar_t name[MAX_PATH] = {};
    std::unique_ptr<wchar_t[]> folder;
    wchar_t notice[256] = {};
    std::atomic<bool> cancelled{false};
    std::atomic<HWND> wake{nullptr};
    bool cancel_posted = false;
    char *path = nullptr;
    char error[256] = {};
};
static const wchar_t *picker_class = L"VideoEditorFilePickerWake";

static constexpr DWORD save_status = 1001;

class save_dialog_events final : public IFileDialogEvents {
    std::atomic<ULONG> references{1};
    IFileDialogCustomize *controls;
public:
    explicit save_dialog_events(IFileDialogCustomize *value) : controls(value) { controls->AddRef(); }
    ~save_dialog_events() { controls->Release(); }
    HRESULT STDMETHODCALLTYPE QueryInterface(REFIID id, void **object) override {
        if (!object) return E_POINTER;
        *object = nullptr;
        if (id != IID_IUnknown && id != IID_IFileDialogEvents) return E_NOINTERFACE;
        *object = static_cast<IFileDialogEvents *>(this);
        AddRef();
        return S_OK;
    }
    ULONG STDMETHODCALLTYPE AddRef() override { return ++references; }
    ULONG STDMETHODCALLTYPE Release() override {
        ULONG remaining = --references;
        if (!remaining) delete this;
        return remaining;
    }
    HRESULT STDMETHODCALLTYPE OnFileOk(IFileDialog *dialog) override {
        IShellItem *item = nullptr;
        PWSTR path = nullptr;
        HRESULT result = dialog->GetResult(&item);
        if (SUCCEEDED(result)) result = item->GetDisplayName(SIGDN_FILESYSPATH, &path);
        bool available = false;
        const wchar_t *message = L"Cannot inspect this destination. Choose another filename or folder.";
        if (SUCCEEDED(result)) {
            DWORD attributes = GetFileAttributesW(path);
            DWORD error = attributes == INVALID_FILE_ATTRIBUTES ? GetLastError() : ERROR_SUCCESS;
            available = error == ERROR_FILE_NOT_FOUND || error == ERROR_PATH_NOT_FOUND;
            if (attributes != INVALID_FILE_ATTRIBUTES)
                message = L"That destination already exists. Enter a different filename to export.";
        }
        CoTaskMemFree(path);
        if (item) item->Release();
        if (!available) controls->SetControlLabel(save_status, message);
        return available ? S_OK : S_FALSE;
    }
    HRESULT STDMETHODCALLTYPE OnFolderChanging(IFileDialog *, IShellItem *) override { return E_NOTIMPL; }
    HRESULT STDMETHODCALLTYPE OnFolderChange(IFileDialog *) override { return E_NOTIMPL; }
    HRESULT STDMETHODCALLTYPE OnSelectionChange(IFileDialog *) override { return E_NOTIMPL; }
    HRESULT STDMETHODCALLTYPE OnShareViolation(IFileDialog *, IShellItem *, FDE_SHAREVIOLATION_RESPONSE *) override { return E_NOTIMPL; }
    HRESULT STDMETHODCALLTYPE OnTypeChange(IFileDialog *) override { return E_NOTIMPL; }
    HRESULT STDMETHODCALLTYPE OnOverwrite(IFileDialog *, IShellItem *, FDE_OVERWRITE_RESPONSE *) override { return E_NOTIMPL; }
};

static LRESULT CALLBACK picker_proc(HWND window, UINT message, WPARAM wparam, LPARAM lparam) {
    if (message == WM_NCCREATE) {
        auto creation = (CREATESTRUCTW *)lparam;
        SetWindowLongPtrW(window, GWLP_USERDATA, (LONG_PTR)creation->lpCreateParams);
    }
    if (message == WM_APP + 2 || (message == WM_TIMER && wparam == 1)) {
        auto picker = (file_picker *)GetWindowLongPtrW(window, GWLP_USERDATA);
        if (picker && picker->dialog && !picker->cancel_posted) {
            // Close() returned S_OK without ending Show on the validated runtime.
            // Use the shell window's normal close handler on its own STA.
            IOleWindow *ole = nullptr;
            HWND shown = nullptr;
            if (SUCCEEDED(picker->dialog->QueryInterface(IID_PPV_ARGS(&ole)))) {
                if (SUCCEEDED(ole->GetWindow(&shown)) && shown)
                    picker->cancel_posted = PostMessageW(shown, WM_CLOSE, 0, 0) != 0;
                ole->Release();
            }
            // Cancellation can arrive before Show creates the shell window.
            if (picker->cancel_posted) KillTimer(window, 1);
            else if (message == WM_APP + 2) SetTimer(window, 1, 50, nullptr);
        }
        return 0;
    }
    return DefWindowProcW(window, message, wparam, lparam);
}

extern "C" file_picker *picker_create(uintptr_t owner) {
    auto picker = new(std::nothrow) file_picker;
    if (picker) picker->owner = (HWND)owner;
    return picker;
}

extern "C" file_picker *picker_create_save(uintptr_t owner, picker_format format, const char *name) {
    auto picker = picker_create(owner);
    if (!picker) return nullptr;
    picker->save = true;
    picker->format = format;
    if (!MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, name, -1, picker->name, MAX_PATH)) {
        delete picker;
        return nullptr;
    }
    return picker;
}

static bool copy_folder(file_picker *picker, const char *folder) {
    if (!*folder) return true;
    int length = MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, folder, -1, nullptr, 0);
    if (!length) return false;
    picker->folder.reset(new(std::nothrow) wchar_t[length]);
    return picker->folder && MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, folder, -1, picker->folder.get(), length);
}

extern "C" file_picker *picker_create_export(uintptr_t owner, picker_format format, const char *name, const char *folder, const char *notice) {
    auto picker = picker_create_save(owner, format, name);
    if (!picker) return nullptr;
    if (!copy_folder(picker, folder) || !MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, notice, -1, picker->notice, 256)) {
        delete picker;
        return nullptr;
    }
    picker->video_export = true;
    return picker;
}

extern "C" file_picker *picker_create_folder(uintptr_t owner, const char *folder) {
    auto picker = picker_create(owner);
    if (!picker) return nullptr;
    if (!copy_folder(picker, folder)) {
        delete picker;
        return nullptr;
    }
    picker->folder_picker = true;
    return picker;
}

static bool open_folder(file_picker *picker) {
    if (!picker->folder) return true;
    IShellItem *item = nullptr;
    HRESULT result = SHCreateItemFromParsingName(picker->folder.get(), nullptr, IID_PPV_ARGS(&item));
    if (FAILED(result)) return false;
    SFGAOF attributes = 0;
    result = item->GetAttributes(SFGAO_FOLDER, &attributes);
    bool opened = SUCCEEDED(result) && (attributes & SFGAO_FOLDER) && SUCCEEDED(picker->dialog->SetFolder(item));
    item->Release();
    return opened;
}

extern "C" file_picker *picker_create_project(uintptr_t owner, project_picker_mode mode, const char *name) {
    auto picker = mode == PROJECT_SAVE ? picker_create_save(owner, PICKER_MP4, name) : picker_create(owner);
    if (picker) picker->project = mode;
    return picker;
}

extern "C" file_picker *picker_create_profile(uintptr_t owner, int save) {
    auto picker = save ? picker_create_save(owner, PICKER_PROFILE, "export-profile.veprofile") : picker_create(owner);
    if (picker) picker->format = PICKER_PROFILE;
    return picker;
}

// Called on a dedicated, locked STA thread; it never touches ImGui or D3D11.
extern "C" int picker_show(file_picker *picker) {
    HRESULT apartment = CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED | COINIT_DISABLE_OLE1DDE);
    if (FAILED(apartment)) {
        snprintf(picker->error, sizeof(picker->error), "Cannot initialize file picker: HRESULT 0x%08lx", (unsigned long)apartment);
        return -1;
    }
    HRESULT result = CoCreateInstance(picker->save ? CLSID_FileSaveDialog : CLSID_FileOpenDialog, nullptr, CLSCTX_INPROC_SERVER, IID_PPV_ARGS(&picker->dialog));
    const COMDLG_FILTERSPEC filters[] = {
        {L"Video files", L"*.mp4;*.mkv;*.mov;*.webm;*.avi;*.m4v;*.ts;*.mts;*.m2ts;*.mpg;*.mpeg;*.wmv"},
        {L"All files", L"*.*"}
    };
    const COMDLG_FILTERSPEC audio_filters[] = {
        {L"Audio files", L"*.wav;*.mp3;*.flac;*.m4a;*.aac;*.ogg;*.opus;*.wma;*.aiff;*.aif"},
        {L"All files", L"*.*"}
    };
    FILEOPENDIALOGOPTIONS options = FOS_FORCEFILESYSTEM | FOS_PATHMUSTEXIST | FOS_NOCHANGEDIR | FOS_DONTADDTORECENT;
    if (picker->folder_picker) options |= FOS_PICKFOLDERS;
    else if (!picker->save) options |= FOS_FILEMUSTEXIST;
    if (picker->project == PROJECT_SAVE) options |= FOS_OVERWRITEPROMPT;
    if (SUCCEEDED(result)) result = picker->dialog->SetOptions(options);
    const COMDLG_FILTERSPEC output = picker->format == PICKER_PNG ? COMDLG_FILTERSPEC{L"PNG image", L"*.png"} :
        picker->format == PICKER_MKV ? COMDLG_FILTERSPEC{L"Matroska video", L"*.mkv"} : COMDLG_FILTERSPEC{L"MP4 video", L"*.mp4"};
    const COMDLG_FILTERSPEC project = {L"Video editor project", L"*.veproj"};
    const COMDLG_FILTERSPEC profile = {L"Video editor export profile", L"*.veprofile"};
    const COMDLG_FILTERSPEC diagnostics = {L"Diagnostics JSON", L"*.json"};
    const bool project_file = picker->project == PROJECT_OPEN || picker->project == PROJECT_SAVE;
    const COMDLG_FILTERSPEC *types = picker->project == PROJECT_IMPORT_AUDIO ? audio_filters : filters;
    UINT type_count = 2;
    const wchar_t *extension = nullptr;
    if (project_file) {
        types = &project;
        type_count = 1;
        extension = L"veproj";
    } else if (picker->format == PICKER_PROFILE) {
        types = &profile;
        type_count = 1;
        extension = L"veprofile";
    } else if (picker->format == PICKER_DIAGNOSTICS) {
        types = &diagnostics;
        type_count = 1;
        extension = L"json";
    } else if (picker->save) {
        types = &output;
        type_count = 1;
        extension = picker->format == PICKER_PNG ? L"png" : picker->format == PICKER_MKV ? L"mkv" : L"mp4";
    }
    const wchar_t *title = picker->save ? L"Export video (new file)" : L"Open video";
    if (picker->video_export) title = L"Export video";
    if (picker->folder_picker) title = L"Choose default export folder";
    if (picker->save && picker->format == PICKER_PNG) title = L"Save frame as PNG (new file)";
    if (picker->format == PICKER_PROFILE) title = picker->save ? L"Export profile (new file)" : L"Import profile";
    if (picker->format == PICKER_DIAGNOSTICS) title = L"Export diagnostics (new file)";
    switch (picker->project) {
    case PROJECT_OPEN: title = L"Open project"; break;
    case PROJECT_SAVE: title = L"Save project"; break;
    case PROJECT_LOCATE: title = L"Locate project video"; break;
    case PROJECT_IMPORT_AUDIO: title = L"Import audio"; break;
    default: break;
    }
    if (SUCCEEDED(result) && !picker->folder_picker) result = picker->dialog->SetFileTypes(type_count, types);
    if (SUCCEEDED(result)) result = picker->dialog->SetTitle(title);
    if (SUCCEEDED(result) && picker->save) result = picker->dialog->SetDefaultExtension(extension);
    if (SUCCEEDED(result) && picker->save) result = picker->dialog->SetFileName(picker->name);
    const bool folder_available = SUCCEEDED(result) && open_folder(picker);
    IFileDialogCustomize *controls = nullptr;
    save_dialog_events *events = nullptr;
    DWORD cookie = 0;
    bool advised = false;
    if (SUCCEEDED(result) && picker->video_export) {
        result = picker->dialog->QueryInterface(IID_PPV_ARGS(&controls));
        if (SUCCEEDED(result)) result = controls->AddText(save_status, picker->notice);
        if (SUCCEEDED(result) && !folder_available) result = controls->AddText(save_status + 1, L"Default export folder unavailable. Choose another folder.");
    }
    if (SUCCEEDED(result) && picker->save && !project_file && !picker->video_export) {
        result = picker->dialog->QueryInterface(IID_PPV_ARGS(&controls));
        if (SUCCEEDED(result)) result = controls->AddText(save_status, L"Choose a new filename. Existing files are not replaced.");
        if (SUCCEEDED(result)) {
            events = new(std::nothrow) save_dialog_events(controls);
            result = events ? S_OK : E_OUTOFMEMORY;
        }
        if (SUCCEEDED(result)) {
            result = picker->dialog->Advise(events, &cookie);
            advised = SUCCEEDED(result);
        }
    }
    WNDCLASSW definition = {};
    definition.lpfnWndProc = picker_proc;
    definition.hInstance = GetModuleHandleW(nullptr);
    definition.lpszClassName = picker_class;
    ATOM registered = 0;
    HWND wake = nullptr;
    if (SUCCEEDED(result)) {
        registered = RegisterClassW(&definition);
        if (!registered) result = HRESULT_FROM_WIN32(GetLastError());
    }
    if (SUCCEEDED(result)) {
        wake = CreateWindowExW(0, picker_class, L"", 0, 0, 0, 0, 0, HWND_MESSAGE, nullptr, definition.hInstance, picker);
        if (!wake) result = HRESULT_FROM_WIN32(GetLastError());
        picker->wake.store(wake);
    }
    if (SUCCEEDED(result)) result = picker->cancelled.load() ? HRESULT_FROM_WIN32(ERROR_CANCELLED) : picker->dialog->Show(picker->owner);
    IShellItem *item = nullptr;
    PWSTR wide = nullptr;
    if (SUCCEEDED(result)) result = picker->dialog->GetResult(&item);
    if (SUCCEEDED(result)) result = item->GetDisplayName(SIGDN_FILESYSPATH, &wide);
    if (SUCCEEDED(result)) {
        int size = WideCharToMultiByte(CP_UTF8, WC_ERR_INVALID_CHARS, wide, -1, nullptr, 0, nullptr, nullptr);
        if (!size) result = HRESULT_FROM_WIN32(GetLastError());
        else {
            picker->path = (char *)malloc(size);
            if (!picker->path) result = E_OUTOFMEMORY;
            else if (!WideCharToMultiByte(CP_UTF8, WC_ERR_INVALID_CHARS, wide, -1, picker->path, size, nullptr, nullptr))
                result = HRESULT_FROM_WIN32(GetLastError());
        }
    }
    CoTaskMemFree(wide);
    if (item) item->Release();
    if (advised) picker->dialog->Unadvise(cookie);
    if (events) events->Release();
    if (controls) controls->Release();
    if (picker->dialog) { picker->dialog->Release(); picker->dialog = nullptr; }
    picker->wake.store(nullptr);
    if (wake) DestroyWindow(wake);
    if (registered) UnregisterClassW(picker_class, definition.hInstance);
    CoUninitialize();
    if (result == HRESULT_FROM_WIN32(ERROR_CANCELLED)) return 0;
    if (FAILED(result)) {
        snprintf(picker->error, sizeof(picker->error), "Cannot open file picker: HRESULT 0x%08lx", (unsigned long)result);
        return -1;
    }
    return 1;
}

extern "C" void picker_cancel(file_picker *picker) {
    picker->cancelled.store(true);
    // A sent notification reaches the STA even inside the shell's modal message filter.
    HWND wake = picker->wake.load();
    if (wake) SendNotifyMessageW(wake, WM_APP + 2, 0, 0);
}
extern "C" const char *picker_path(file_picker *picker) { return picker->path; }
extern "C" const char *picker_error(file_picker *picker) { return picker->error; }
extern "C" void picker_free(file_picker *picker) { free(picker->path); delete picker; }
