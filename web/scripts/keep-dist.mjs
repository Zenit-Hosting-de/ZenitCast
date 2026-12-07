// The production build empties ../internal/web/dist. Restore the placeholder
// that keeps the directory in git, so the Go embed path always exists.
import { writeFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

writeFileSync(fileURLToPath(new URL('../../internal/web/dist/.gitkeep', import.meta.url)), '');
