#include <stdio.h>
#include <string.h>
#include "libaisfixture.h"

int main(void) {
    const char *input = "[[[[[[[[null,\"你好🙂 typed host\"]],\"model\"]]]],[[[null,1]]]],[0]]";
    int count = -1;
    int bytes = -1;
    int status = ais_fixture_decode((char *)input, (int)strlen(input), &count, &bytes);
    printf("{\"status\":%d,\"count\":%d,\"textBytes\":%d}\n", status, count, bytes);
    return status == 0 && count == 1 && bytes == 21 ? 0 : 1;
}
