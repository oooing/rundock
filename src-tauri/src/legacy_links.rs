//! One-time fallback for Windows WebView stores that skipped a damaged log
//! block. Never open LevelDB for writing or expose arbitrary storage keys.
use std::{fs, io, path::Path};
use tauri::Manager;

const KEY: &[u8] = b"_http://tauri.localhost\0\x01rundock.ui.quickLinks";
const BLOCK: usize = 32 * 1024;

#[tauri::command]
pub async fn recover_legacy_links(app: tauri::AppHandle) -> Result<Option<String>, String> {
    if cfg!(debug_assertions) || !cfg!(windows) {
        return Ok(None);
    }
    let dir = app
        .path()
        .app_local_data_dir()
        .map_err(|e| e.to_string())?
        .join("EBWebView/Default/Local Storage/leveldb");
    tauri::async_runtime::spawn_blocking(move || read_snapshot(&dir))
        .await
        .map_err(|e| e.to_string())?
        .map_err(|e| e.to_string())
}

fn read_snapshot(dir: &Path) -> io::Result<Option<String>> {
    use std::io::Read;
    let entries = match fs::read_dir(dir) {
        Err(e) if e.kind() == io::ErrorKind::NotFound => return Ok(None),
        other => other?,
    };
    let mut latest = None;
    for entry in entries {
        let entry = entry?;
        let path = entry.path();
        if path.extension().and_then(|s| s.to_str()) != Some("log") || !entry.file_type()?.is_file()
        {
            continue;
        }
        if let Some(id) = path
            .file_stem()
            .and_then(|s| s.to_str())
            .and_then(|s| s.parse::<u64>().ok())
        {
            if latest.as_ref().map_or(true, |(prev, _)| id > *prev) {
                latest = Some((id, path));
            }
        }
    }
    let Some((_, path)) = latest else {
        return Ok(None);
    };
    let mut data = Vec::new();
    const LIMIT: u64 = 8 * 1024 * 1024;
    fs::File::open(path)?
        .take(LIMIT + 1)
        .read_to_end(&mut data)?;
    if data.len() as u64 > LIMIT {
        return Ok(None);
    }
    Ok(recover_snapshot(&data))
}

// LevelDB log_format.md: CRC32C over record type and payload, masked on disk.
fn masked_crc(data: &[u8]) -> u32 {
    let mut crc = !0u32;
    for byte in data {
        crc ^= *byte as u32;
        for _ in 0..8 {
            crc = (crc >> 1) ^ (0x82f63b78 & 0u32.wrapping_sub(crc & 1));
        }
    }
    (!crc).rotate_right(15).wrapping_add(0xa282ead8)
}

fn field<'a>(input: &mut &'a [u8]) -> Option<&'a [u8]> {
    let mut len = 0usize;
    // A complete record in one 32 KiB block needs at most three varint bytes.
    for shift in [0, 7, 14] {
        let (&byte, rest) = input.split_first()?;
        *input = rest;
        len |= usize::from(byte & 127) << shift;
        if byte < 128 {
            let value = input.get(..len)?;
            *input = &input[len..];
            return Some(value);
        }
    }
    None
}

fn recover_snapshot(log: &[u8]) -> Option<String> {
    // Do not fall back to an older value if the newest write was deleted,
    // incomplete or damaged. Only accept a complete, checksummed WriteBatch.
    let pos = log.windows(KEY.len()).rposition(|key| key == KEY)?;
    let block = &log[pos / BLOCK * BLOCK..log.len().min((pos / BLOCK + 1) * BLOCK)];
    let key_offset = pos % BLOCK;
    let mut damaged = false;
    let mut start = 0;
    while start + 7 <= key_offset {
        let header = &block[start..start + 7];
        let size = u16::from_le_bytes([header[4], header[5]]) as usize;
        let end = start + 7 + size;
        let expected = u32::from_le_bytes(header[..4].try_into().ok()?);
        if end > block.len()
            || !(1..=4).contains(&header[6])
            || (damaged && (end <= key_offset || header[6] != 1))
            || masked_crc(&block[start + 6..end]) != expected
        {
            damaged = true;
            start += 1;
            continue;
        }
        if end <= key_offset {
            start = end;
            continue;
        }
        // Healthy blocks belong to normal localStorage migration.
        if !damaged || header[6] != 1 {
            return None;
        }
        return decode_batch(&block[start + 7..end]);
    }
    None
}

fn decode_batch(batch: &[u8]) -> Option<String> {
    let count = u32::from_le_bytes(batch.get(8..12)?.try_into().ok()?);
    let mut input = &batch[12..];
    let mut value = None;
    for _ in 0..count {
        let (&tag, rest) = input.split_first()?;
        input = rest;
        let key = field(&mut input)?;
        let item = match tag {
            0 => None,
            1 => Some(field(&mut input)?),
            _ => return None,
        };
        if key == KEY {
            value = item;
        }
    }
    if !input.is_empty() {
        return None;
    }
    let (&encoding, bytes) = value?.split_first()?;
    let text = match encoding {
        0 if bytes.len() % 2 == 0 => {
            let units: Vec<_> = bytes
                .chunks_exact(2)
                .map(|p| u16::from_le_bytes([p[0], p[1]]))
                .collect();
            String::from_utf16(&units).ok()?
        }
        1 => bytes.iter().copied().map(char::from).collect(),
        _ => return None,
    };
    Some(text)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn record(value: Option<&str>) -> Vec<u8> {
        let mut batch = vec![0; 8];
        batch.extend(1u32.to_le_bytes());
        batch.extend([value.is_some() as u8, KEY.len() as u8]);
        batch.extend(KEY);
        if let Some(text) = value {
            let bytes: Vec<_> = text.encode_utf16().flat_map(u16::to_le_bytes).collect();
            assert!(bytes.len() < 127);
            batch.extend([bytes.len() as u8 + 1, 0]);
            batch.extend(bytes);
        }
        let mut result = vec![0; 4];
        result.extend((batch.len() as u16).to_le_bytes());
        result.push(1);
        result.extend(batch);
        let crc = masked_crc(&result[6..]);
        result[..4].copy_from_slice(&crc.to_le_bytes());
        result
    }

    #[test]
    fn skipped_record_is_restored_only_from_damaged_block() {
        let text = r#"{"project":[{"name":"站点"}]}"#;
        let entry = record(Some(text));
        assert_eq!(recover_snapshot(&entry), None);
        let mut log = vec![0; BLOCK + 57];
        log.extend(&entry);
        assert_eq!(recover_snapshot(&log).as_deref(), Some(text));
        let end = log.len();
        log[end - 1] ^= 1;
        assert_eq!(recover_snapshot(&log), None);
        assert_eq!(recover_snapshot(&log[..end - 1]), None);
    }

    #[test]
    fn last_write_including_deletion_wins() {
        let mut log = vec![0; 100];
        log.extend(record(Some(r#"{"one":[]}"#)));
        log.extend(record(Some("{}")));
        assert_eq!(recover_snapshot(&log).as_deref(), Some("{}"));
        log.extend(record(None));
        assert_eq!(recover_snapshot(&log), None);
    }
}
