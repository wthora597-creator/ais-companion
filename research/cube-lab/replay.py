"""Generate the previous round's synthetic text frames and replay them in Python."""
import argparse
import codecs
import json
from pathlib import Path
import resource
import statistics
import time

SIZES = (16 << 10, 128 << 10, 1 << 20)
COUNTS = (256, 4096)
DELTA = '你好🙂 scripted response'
CHUNK_BYTES = 4096


def encode(value):
    return json.dumps(value, ensure_ascii=False, separators=(',', ':')).encode('utf-8')


def generate(folder):
    folder.mkdir(parents=True, exist_ok=True)
    for size in SIZES:
        payload = {'messages': [{'role': 'user', 'content': '语料📚abc.' * (size // 14)}]}
        (folder / f'request-{size}.json').write_bytes(encode(payload))
    frame = [[[[[[None, DELTA]], 'model']]]]
    for count in COUNTS:
        response = [[*([frame] * count), [[[None, 1]]]], [0]]
        (folder / f'response-{count}.json').write_bytes(encode(response))


def replay(folder):
    from aistudio_api.infrastructure.gateway.stream_parser import IncrementalJSONStreamParser
    from aistudio_api.infrastructure.gateway.wire_parser import parse_response_chunk

    def run(request, response, count):
        messages = json.loads(request)['messages']
        assert len(messages) == 1 and messages[0]['role'] == 'user' and messages[0]['content']
        parser = IncrementalJSONStreamParser()
        unicode = codecs.getincrementaldecoder('utf-8')()
        deltas, text_bytes, finish = 0, 0, None

        def consume(chunks):
            nonlocal deltas, text_bytes, finish
            for chunk in chunks:
                candidate = parse_response_chunk(chunk)
                if candidate.text:
                    deltas += 1
                    text_bytes += len(candidate.text.encode('utf-8'))
                if candidate.finish_reason is not None:
                    finish = candidate.finish_reason

        for offset in range(0, len(response), CHUNK_BYTES):
            consume(parser.feed(unicode.decode(response[offset:offset + CHUNK_BYTES])))
        consume(parser.feed(unicode.decode(b'', final=True)))
        consume(parser.finish())
        assert (deltas, text_bytes, finish) == (count, count * len(DELTA.encode('utf-8')), 1)

    results = []
    for size in SIZES:
        request = (folder / f'request-{size}.json').read_bytes()
        for count in COUNTS:
            response = (folder / f'response-{count}.json').read_bytes()
            for _ in range(3):
                run(request, response, count)
            samples = []
            cpu_start = time.process_time()
            for _ in range(30):
                start = time.perf_counter()
                run(request, response, count)
                samples.append((time.perf_counter() - start) * 1000)
            cpu_seconds = time.process_time() - cpu_start
            results.append(dict(request_bytes=len(request), response_bytes=len(response), frames=count,
                                p50_ms=statistics.median(samples), p95_ms=sorted(samples)[28],
                                cpu_total_ms=cpu_seconds * 1000))
    print(json.dumps(dict(cases=results, max_rss_kib=resource.getrusage(resource.RUSAGE_SELF).ru_maxrss), indent=2))


if __name__ == '__main__':
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument('action', choices=('generate', 'replay'))
    cli.add_argument('folder', type=Path)
    options = cli.parse_args()
    (generate if options.action == 'generate' else replay)(options.folder)
