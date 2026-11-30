use std::fs::OpenOptions;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::time::{SystemTime, UNIX_EPOCH};

// No caller-supplied path or filename; create_new prevents replacing a user file.
pub fn save(directory: &Path, content: &str) -> Result<PathBuf, String> {
    if content.len() > 16 * 1024 * 1024 {
        return Err("Журнал слишком большой для экспорта".into());
    }
    let stamp = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map_err(|_| "Не удалось определить время экспорта")?
        .as_nanos();
    let path = directory.join(format!("router-box-events-{stamp}.json"));
    let mut options = OpenOptions::new();
    options.write(true).create_new(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        options.mode(0o600);
    }
    let mut file = options
        .open(&path)
        .map_err(|_| "Не удалось создать файл в папке «Загрузки»")?;
    if file.write_all(content.as_bytes()).is_err() {
        drop(file);
        let _ = std::fs::remove_file(&path);
        return Err("Не удалось записать журнал".into());
    }
    Ok(path)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn export_uses_private_unique_files_and_preserves_content() {
        let dir = std::env::temp_dir().join(format!(
            "routebox-export-test-{}-{}",
            std::process::id(),
            SystemTime::now()
                .duration_since(UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        std::fs::create_dir(&dir).unwrap();
        let first = save(&dir, "{\"events\":[]}").unwrap();
        let second = save(&dir, "second").unwrap();
        assert_ne!(first, second);
        assert_eq!(std::fs::read_to_string(&first).unwrap(), "{\"events\":[]}");
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            assert_eq!(
                std::fs::metadata(&first).unwrap().permissions().mode() & 0o777,
                0o600
            );
        }
        assert!(save(&dir.join("missing"), "{}").is_err());
        assert!(save(&dir, &"x".repeat(16 * 1024 * 1024 + 1)).is_err());
        assert_eq!(std::fs::read_dir(&dir).unwrap().count(), 2);
        std::fs::remove_dir_all(&dir).unwrap();
    }
}
