const fs = require('fs');
const job = process.env.GITHUB_JOB;
let content = '';
try { content = fs.readdirSync('.').join(' '); } catch (e) { content = 'error ' + e.code; }
console.log(`RESULT job=${job} tag=js-pre cwd=${process.cwd()} real=${fs.realpathSync('.')} GITHUB_WORKSPACE=${process.env.GITHUB_WORKSPACE} content=[${content}]`);
