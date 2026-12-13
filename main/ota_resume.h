#pragma once

#include <algorithm>
#include <cstddef>
#include <string>

// The caller keeps its partially filled flash page across HTTP reconnections.
class OtaResume {
public:
    OtaResume(size_t total, const std::string& tag, const std::string& ranges)
        : total_(total), tag_(tag), resumable_(ranges == "bytes" && tag.size() == 66 &&
              tag.front() == '"' && tag.back() == '"' &&
              tag.find_first_not_of("0123456789abcdef", 1) == 65) {}

    template <class Client, class Factory>
    int Read(Client& http, const std::string& url, char* dst, size_t capacity, Factory create) {
        if (received_ == total_) return 0;
        const auto limit = std::min(capacity, total_ - received_);
        while (true) {
            if (http) {
                auto result = http->Read(dst, limit);
                if (result && *result > 0) {
                    if (static_cast<size_t>(*result) > limit) return -1;
                    received_ += *result;
                    return *result;
                }
            }
            if (!resumable_ || retries_ >= 3 || url.compare(0, 8, "https://") != 0) return -1;
            http.reset();
            http = create(++retries_);
            if (!http) continue;
            const auto offset = std::to_string(received_);
            http->SetHeader("Range", "bytes=" + offset + "-");
            http->SetHeader("If-Match", tag_);
            if (!http->Open("GET", url)) {
                http.reset();
                continue;
            }
            auto status = http->GetStatusCode();
            if (!status || *status >= 500) {
                http.reset();
                continue;
            }
            const auto expected = "bytes " + offset + "-" + std::to_string(total_ - 1) + "/" + std::to_string(total_);
            if (*status != 206 || http->GetBodyLength() != total_ - received_ ||
                http->GetResponseHeader("ETag") != tag_ || http->GetResponseHeader("Content-Range") != expected) {
                return -1;
            }
        }
    }

private:
    size_t total_;
    std::string tag_;
    bool resumable_;
    size_t received_ = 0;
    int retries_ = 0;
};