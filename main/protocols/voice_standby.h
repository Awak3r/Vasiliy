#pragma once
#include "intercom.h"
#include <chrono>
#include <condition_variable>
#include <functional>
#include <mutex>
#include <utility>
#include <string>

// Register callbacks before TLS connect. Never replace a WebSocket callback
// concurrently with its receive task. Only the active channel may see audio.
class StandbyDispatch {
public:
    using Data = std::function<void(const char*, size_t, bool)>;
    explicit StandbyDispatch(std::function<void()> hint = {}) : hint_(std::move(hint)) {}
    bool Begin() {
        std::lock_guard lock(mu_);
        if (closed_ || pending_ || wake_pending_ || active_) return false;
        pending_ = true;
        ota_offer_ = false;
        result_ = intercom::Inbox::Unavailable;
        return true;
    }
    void Receive(const char* data, size_t n, bool binary) {
        std::unique_lock lock(mu_);
        if (closed_) return;
        const std::string_view frame(data, n);
        // Legacy servers could push this between any two standby frames,
        // including just as the socket is upgraded to an active route.
        if (!binary && frame == "ota!") return;
        if (active_) {
            lock.unlock();
            data_(data, n, binary);
            return;
        }
        if (hint_ && !binary && std::string_view(data, n) == "wake!") {
            lock.unlock();
            hint_();
            return;
        }
        if (wake_pending_) {
            if (binary && (frame == "WE1" || (n >= 32 && n <= 44 && frame.starts_with("WA1")))) {
                wake_reply_.assign(data, n);
            } else {
                closed_ = true;
            }
            wake_pending_ = false;
            cv_.notify_one();
            return;
        }
        if (!pending_ || binary) {
            closed_ = true;
        } else if (frame == "ready" || frame == "ready1" || frame == "ready2") {
            wake_diag_ = frame != "ready";
            wake_link_ = frame == "ready2";
            result_ = intercom::Inbox::Ready;
        } else if (frame == "empty" || frame == "empty1" || frame == "empty2" || frame == "empty-ota2") {
            wake_diag_ = frame != "empty";
            ota_offer_ = frame == "empty-ota2";
            wake_link_ = frame == "empty2" || ota_offer_;
            result_ = intercom::Inbox::Empty;
        } else {
            closed_ = true;
        }
        pending_ = false;
        cv_.notify_one();
    }
    void Disconnect() {
        std::unique_lock lock(mu_);
        if (closed_) return;
        closed_ = true;
        cv_.notify_one();
        if (active_) {
            lock.unlock();
            disconnected_();
        }
    }
    intercom::Inbox Wait() {
        std::unique_lock lock(mu_);
        if (!cv_.wait_for(lock, std::chrono::seconds(2), [this] { return closed_ || !pending_; })) closed_ = true;
        return closed_ ? intercom::Inbox::Unavailable : result_;
    }
    bool BeginWake() {
        std::lock_guard lock(mu_);
        if (!wake_link_ || closed_ || active_ || pending_ || wake_pending_) return false;
        ota_offer_ = false;
        wake_pending_ = true;
        wake_reply_.clear();
        return true;
    }
    std::string WaitWake() {
        std::unique_lock lock(mu_);
        if (!cv_.wait_for(lock, std::chrono::milliseconds(2400), [this] { return closed_ || !wake_pending_; })) closed_ = true;
        return closed_ ? std::string{} : std::move(wake_reply_);
    }
    bool HasOtaOffer() {
        std::lock_guard lock(mu_);
        return ota_offer_ && !closed_ && !active_ && !pending_ && !wake_pending_;
    }
    bool HasWakeDiagnostics() { std::lock_guard lock(mu_); return wake_diag_ && !closed_ && !active_; }
    bool Activate(Data data, std::function<void()> disconnected) {
        std::lock_guard lock(mu_);
        if (closed_ || pending_ || wake_pending_ || active_ || result_ == intercom::Inbox::Unavailable || !data || !disconnected) return false;
        data_ = std::move(data);
        disconnected_ = std::move(disconnected);
        active_ = true;
        return true;
    }
private:
    std::mutex mu_;
    std::condition_variable cv_;
    bool closed_ = false, active_ = false, pending_ = false, wake_diag_ = false;
    bool wake_link_ = false, wake_pending_ = false, ota_offer_ = false;
    std::string wake_reply_;
    intercom::Inbox result_ = intercom::Inbox::Unavailable;
    const std::function<void()> hint_;
    Data data_;
    std::function<void()> disconnected_;
};
