use zed_extension_api::{self as zed, Result};

struct PgoExtension;

impl zed::Extension for PgoExtension {
    fn new() -> Self {
        Self
    }

    fn language_server_command(
        &mut self,
        _language_server_id: &zed::LanguageServerId,
        worktree: &zed::Worktree,
    ) -> Result<zed::Command> {
        let path = worktree
            .which("pgo")
            .ok_or_else(|| "pgo binary not found in PATH; install it with `go install github.com/Liphium/pgo/checker/cmd/pgo@latest`".to_string())?;

        Ok(zed::Command {
            command: path,
            args: vec!["lsp".to_string()],
            env: Default::default(),
        })
    }
}

zed::register_extension!(PgoExtension);
