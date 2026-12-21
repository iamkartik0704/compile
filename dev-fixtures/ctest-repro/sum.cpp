#include <iostream>
#include <string_view>

int main(int argc, char** argv) {
    const int value = 3 + 4;
    if (argc == 2 && std::string_view(argv[1]) == "valid") {
        return value == 7 ? 0 : 1;
    }
    if (value == 8) {
        return 0;
    }
    std::cerr << "Expected 8, got " << value << '\n';
    return 1;
}
