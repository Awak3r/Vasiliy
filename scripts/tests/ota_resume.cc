#include <cassert>
#include <cstring>
#include <map>
#include <memory>
#include <optional>
#include <string>
#include "ota_resume.h"

struct Response {
    std::string body;
    int status;
    size_t length;
    std::map<std::string, std::string> headers, request;
    bool Open(const std::string&, const std::string&) { return true; }
    void SetHeader(std::string key, std::string value) { request[key] = value; }
    std::string GetResponseHeader(std::string key) { return headers[key]; }
    std::optional<int> GetStatusCode() { return status; }
    size_t GetBodyLength() { return length; }
    std::optional<int> Read(char* dst, size_t count) {
        if (body.empty() && status == 200) return std::nullopt;
        auto n = std::min(body.size(), count);
        std::memcpy(dst, body.data(), n);
        body.erase(0, n);
        return n;
    }
};

int main() {
    const std::string tag = "\"" + std::string(64, 'a') + "\"";
    for (int scenario = 0; scenario < 7; ++scenario) {
        int retries = 0;
        auto create = [&](int attempt) {
            auto h = std::make_unique<Response>();
            h->status = attempt ? 206 : 200;
            h->length = attempt ? 5 : 8;
            h->headers["ETag"] = tag;
            h->headers["Content-Range"] = "bytes 3-7/8";
            h->body = attempt ? "defgh" : "abc";
            if (scenario == 6) h->headers.erase("ETag");
            if (attempt) {
                ++retries;
                if (scenario == 1) h->status = 200;
                if (scenario == 2) h->headers["ETag"] = "\"other\"";
                if (scenario == 3) h->headers["Content-Range"] = "bytes 2-6/8";
                if (scenario == 4) h->length = 4;
                if (scenario == 5) h->body.clear();
            }
            return h;
        };
        auto h = create(0);
        OtaResume reader(8, h->GetResponseHeader("ETag"), "bytes");
        char data[8]{};
        assert(reader.Read(h, "https://test", data, 8, create) == 3);
        int n = reader.Read(h, "https://test", data + 3, 5, create);
        if (!scenario) {
            assert(n == 5 && std::string(data, 8) == "abcdefgh");
            assert(h->request["Range"] == "bytes=3-" && h->request["If-Match"] == tag);
            assert(reader.Read(h, "https://test", data, 8, create) == 0);
        } else {
            assert(n == -1);
        }
        assert(retries == (scenario == 5 ? 3 : scenario == 6 ? 0 : 1));
    }
}