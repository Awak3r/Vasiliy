#include "intercom.h"

#include <cassert>

int main() {
    using namespace intercom;
    assert(FxFirmware("https://vasiliy-awak3r.fxtun.ru/voice/firmware/" + std::string(48, 'a')));
    assert(!FxFirmware("https://vasiliy-awak3r.fxtun.ru.evil/voice/firmware/" + std::string(48, 'a')));
    assert(!FxFirmware("https://ota.awak3r.ru/voice/firmware/" + std::string(48, 'a')));
    assert(!FxFirmware("https://vasiliy-awak3r.fxtun.ru/voice/firmware/" + std::string(48, '/')));
    constexpr auto fx = "wss://vasiliy-awak3r.fxtun.ru/voice/ws";
    assert(InboxUrl(fx, 1) == "https://vasiliy-awak3r.fxtun.ru/voice/ws?inbox=1");
    assert(InboxUrl("wss://vasiliy-awak3r.fxtun.ru.evil/voice/ws", 1).empty());
    assert(InboxUrl(fx, 2).empty());
    constexpr auto ws = "wss://ota.awak3r.ru/voice/ws";
    assert(VoiceUrl(ws, 1) == fx);
    assert(std::string_view(WakeUrl(ws, 0)) == "https://vasiliy-awak3r.fxtun.ru/voice/wake");
    assert(std::string_view(WakeUrl(ws, 1)) == WakeUrl(fx, 1));
    assert(std::string_view(WakeUrl(fx, 0)) == WakeUrl(fx, 1));
    assert(WakeUrl(fx, 1) != nullptr);
    assert(WakeUrl(fx, 2) == nullptr);
    assert(WakeUrl(ws, 2) == nullptr);
    assert(WakeUrl("wss://vasiliy-awak3r.fxtun.ru.evil/voice/ws", 1) == nullptr);
    assert(WakeUrl("wss://vasiliy-awak3r.fxtun.ru/voice/ws?extra=1", 1) == nullptr);
    assert(VoiceUrl(ws, 2) == ws);
    assert(VoiceUrl("wss://elsewhere/", 1) == "wss://elsewhere/");
    assert(InboxUrl(ws, 0) == "https://ota.awak3r.ru/voice/ws?inbox=1");
    assert(InboxUrl(ws, 1) == "https://ota.awak3r.ru/voice/ws?inbox=1");
    assert(InboxUrl(ws, 2).empty());
    assert(InboxUrl("ws://ota.awak3r.ru/voice/ws", 1).empty());
    assert(InboxUrl("wss://ota.awak3r.ru.evil.example/voice/ws", 1).empty());
    assert(InboxUrl("wss://ota.awak3r.ru/voice/ws?secret=ignored", 1).empty());
    assert(InboxUrl("wss://ota.awak3r.ru/voice/ws/", 1).empty());
    assert(Authorization("test_token") == "Bearer test_token");
    assert(Authorization("Bearer test_token") == "Bearer test_token");
    assert(Authorization("Basic test_token").empty());
    assert(Authorization("Bearer ").empty());
    assert(Authorization("Bearer token\r\nX-Test: secret").empty());
    assert(PollStatus(200) == Inbox::Ready);
    assert(PollStatus(204) == Inbox::Empty);
    assert(PollStatus(401) == Inbox::Unauthorized);
    assert(PollStatus(301) == Inbox::Unavailable);
    assert(PollStatus(429) == Inbox::Unavailable);
    assert(PollStatus(-1) == Inbox::Unavailable);

    Receive playback;
    assert(!playback.Start());
    playback.Begin();
    assert(!playback.AcceptsAudio() && !playback.Complete() && !playback.CanFinish(true));
    assert(playback.Start() && !playback.Start());
    assert(playback.AcceptsAudio());
    playback.Stop();
    assert(!playback.AcceptsAudio() && !playback.Start());
    assert(playback.Complete() && !playback.CanFinish(false) && !playback.CanFinish(true));
    assert(playback.CanFinish(true, true));  // Fallback when peer does not close.
    playback.Disconnect();
    assert(playback.Complete() && !playback.CanFinish(false) && playback.CanFinish(true));

    playback.Begin();
    playback.Disconnect();
    assert(!playback.Complete() && !playback.HadSpeech() && playback.CanFinish(true));
    playback.Begin();
    assert(playback.Start());
    playback.Disconnect();
    assert(!playback.Complete() && playback.HadSpeech() && !playback.CanFinish(false) && playback.CanFinish(true));
}