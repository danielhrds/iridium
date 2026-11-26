#include "native_windows.h"
#include <windows.h>
#include <string>
#include <string.h>
#include <vector>

namespace {
constexpr WORD message_id = 1004;

// Windows expects each control to start on a DWORD boundary and reads
// the class, title and creation data immediately after the fixed header.
template<typename T> void append(std::vector<WORD> &words, const T &value) {
    static_assert(sizeof(T) % sizeof(WORD) == 0);
    size_t offset = words.size();
    words.resize(offset + sizeof(T) / sizeof(WORD));
    memcpy(words.data() + offset, &value, sizeof(T));
}
void append_text(std::vector<WORD> &words, const wchar_t *value) {
    do { words.push_back(*value); } while (*value++);
}
void append_control(std::vector<WORD> &words, const DLGITEMTEMPLATE &item, WORD type, const wchar_t *label) {
    if (words.size() % 2) words.push_back(0);
    append(words, item);
    words.push_back(0xffff);
    words.push_back(type);
    append_text(words, label);
    words.push_back(0);
}

struct recovery_dialog {
    std::wstring message;
    bool can_save, unsaved;
};
INT_PTR CALLBACK recovery_dialog_proc(HWND dialog, UINT message, WPARAM wparam, LPARAM lparam) {
    if (message == WM_INITDIALOG) {
        const auto &state = *reinterpret_cast<const recovery_dialog *>(lparam);
        SetWindowLongPtrW(dialog, DWLP_USER, state.unsaved);
        SetDlgItemTextW(dialog, message_id, state.message.c_str());
        EnableWindow(GetDlgItem(dialog, RECOVERY_SAVE), state.can_save);
        return TRUE;
    }
    if (message == WM_COMMAND) {
        switch (LOWORD(wparam)) {
        case RECOVERY_SAVE:
        case RECOVERY_REOPEN:
        case RECOVERY_CLOSE:
            EndDialog(dialog, LOWORD(wparam));
            return TRUE;
        case IDCANCEL:
            if (!GetWindowLongPtrW(dialog, DWLP_USER)) EndDialog(dialog, RECOVERY_CLOSE);
            return TRUE;
        }
    }
    if (message == WM_CLOSE) {
        if (!GetWindowLongPtrW(dialog, DWLP_USER)) EndDialog(dialog, RECOVERY_CLOSE);
        return TRUE;
    }
    return FALSE;
}
std::vector<WORD> recovery_template(bool unsaved) {
    constexpr DWORD control = WS_CHILD | WS_VISIBLE | WS_TABSTOP;
    std::vector<WORD> words;
    append(words, DLGTEMPLATE{WS_POPUP | WS_CAPTION | WS_SYSMENU | DS_MODALFRAME | DS_CENTER | DS_SETFONT,
                              0, 4, 0, 0, 290, 103});
    words.push_back(0); // No menu.
    words.push_back(0); // Use the default dialog class.
    append_text(words, L"Graphics device lost");
    words.push_back(9);
    append_text(words, L"Segoe UI");
    append_control(words, {control | WS_BORDER | WS_VSCROLL | ES_MULTILINE | ES_READONLY, 0, 7, 7, 276, 69, message_id}, 0x81, L"");
    append_control(words, {control | BS_PUSHBUTTON, 0, 7, 83, 81, 14, RECOVERY_SAVE}, 0x80, L"Save Project\u2026");
    append_control(words, {control | BS_DEFPUSHBUTTON, 0, 99, 83, 81, 14, RECOVERY_REOPEN}, 0x80, L"Reopen");
    append_control(words, {control | BS_PUSHBUTTON, 0, 191, 83, 92, 14, RECOVERY_CLOSE}, 0x80,
                   unsaved ? L"Discard and close" : L"Close");
    return words;
}
}

extern "C" int host_recovery_dialog(const char *message, int can_save, int unsaved) {
    recovery_dialog state = {L"The graphics device was lost.", can_save != 0, unsaved != 0};
    int size = MultiByteToWideChar(CP_UTF8, 0, message, -1, nullptr, 0);
    if (size > 1) {
        state.message.resize(size);
        MultiByteToWideChar(CP_UTF8, 0, message, -1, state.message.data(), size);
        state.message.pop_back();
    }
    auto words = recovery_template(state.unsaved);
    HWND owner = reinterpret_cast<HWND>(host_window_handle());
    INT_PTR action = DialogBoxIndirectParamW(GetModuleHandleW(nullptr), reinterpret_cast<const DLGTEMPLATE *>(words.data()),
                                             owner, recovery_dialog_proc, reinterpret_cast<LPARAM>(&state));
    if (action != -1) return static_cast<int>(action);

    state.message += can_save ? L"\r\n\r\nYes: Save Project. No: Reopen." : L"\r\n\r\nNo: Reopen.";
    state.message += unsaved ? L" Cancel: discard edits and close." : L" Cancel: close.";
    switch (MessageBoxW(owner, state.message.c_str(), L"Graphics device lost", MB_YESNOCANCEL | MB_ICONERROR)) {
    case IDYES: return can_save ? RECOVERY_SAVE : RECOVERY_REOPEN;
    case IDNO: return RECOVERY_REOPEN;
    default:
        if (!unsaved || MessageBoxW(owner, L"Discard unsaved edits and close?", L"Graphics device lost",
                                    MB_YESNO | MB_ICONWARNING | MB_DEFBUTTON2) == IDYES) return RECOVERY_CLOSE;
        return RECOVERY_REOPEN;
    }
}

#ifdef VIDEO_EDITOR_NATIVE_TESTS
extern "C" int host_test_recovery_dialog() {
    recovery_dialog state = {L"The graphics device was lost.", false, true};
    auto words = recovery_template(state.unsaved);
    HWND dialog = CreateDialogIndirectParamW(GetModuleHandleW(nullptr), reinterpret_cast<const DLGTEMPLATE *>(words.data()),
                                             nullptr, recovery_dialog_proc, reinterpret_cast<LPARAM>(&state));
    if (!dialog) return 0;
    wchar_t label[40];
    bool valid = GetDlgItem(dialog, RECOVERY_SAVE) && !IsWindowEnabled(GetDlgItem(dialog, RECOVERY_SAVE)) &&
                 GetDlgItemTextW(dialog, RECOVERY_REOPEN, label, 40) && wcscmp(label, L"Reopen") == 0 &&
                 GetDlgItemTextW(dialog, RECOVERY_CLOSE, label, 40) && wcscmp(label, L"Discard and close") == 0;
    DestroyWindow(dialog);
    return valid;
}
#endif
