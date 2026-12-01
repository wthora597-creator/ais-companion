#[link(name = "aisfixture")]
unsafe extern "C" {
    fn ais_fixture_decode(bytes: *const u8, len: i32, deltas: *mut i32, text_bytes: *mut i32) -> i32;
}

fn main() {
    let packet = r#"[[[[[[[[null,"你好🙂 typed host"]],"model"]]]],[[[null,1]]]],[0]]"#.as_bytes();
    let mut deltas = -1;
    let mut text_bytes = -1;
    let status = unsafe {
        ais_fixture_decode(packet.as_ptr(), packet.len().try_into().unwrap(), &mut deltas, &mut text_bytes)
    };
    assert_eq!((status, deltas, text_bytes), (0, 1, 21));
    println!(r#"{{"status":{status},"deltas":{deltas},"textBytes":{text_bytes}}}"#);
}
