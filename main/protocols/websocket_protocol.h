#ifndef _WEBSOCKET_PROTOCOL_H_
#define _WEBSOCKET_PROTOCOL_H_


#include "protocol.h"
#include "intercom.h"

#include <web_socket.h>
#include <freertos/FreeRTOS.h>
#include <freertos/event_groups.h>

#define WEBSOCKET_PROTOCOL_SERVER_HELLO_EVENT (1 << 0)
#define WEBSOCKET_PROTOCOL_STANDBY_LOST_EVENT (1 << 1)

class WebsocketProtocol : public Protocol {
public:
    WebsocketProtocol();
    ~WebsocketProtocol();

    bool Start() override;
    bool SendAudio(std::unique_ptr<AudioStreamPacket> packet) override;
    bool OpenAudioChannel() override;
    bool SupportsIntercom() const override;
    bool OpenIntercomChannel() override;
    static intercom::Inbox PollIntercomInbox(uint64_t& ota_offer);
    // Main loop claims the ticket; worker reports its expiry or 0 on failure.
    static bool AckStandbyOta(uint64_t offer, std::function<bool()> can_write,
                              std::function<void(int64_t)> done);
    static void DropStandby();
    // false: no negotiated idle link, so the caller may use HTTPS. true with
    // empty reply: attempted; do not resend the same candidate.
    static bool CheckWakeStandby(std::string& sealed, std::string& reply, int64_t& sent_at);
    void CloseAudioChannel(bool send_goodbye = true) override;
    bool IsAudioChannelOpened() const override;
    bool HasLiveAudioChannel() const override;

private:
    EventGroupHandle_t event_group_handle_;
    std::shared_ptr<WebSocket> websocket_;
    int version_ = 1;
    bool receive_only_ = false;

    void ParseServerHello(const cJSON* root);
    bool SendText(const std::string& text) override;
    bool OpenChannel(bool receive_only, bool use_parked = true);
    std::string GetHelloMessage(bool timer_enabled, bool intercom_enabled);
};

#endif
