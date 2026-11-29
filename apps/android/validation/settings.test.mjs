import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const source=readFileSync(new URL('../app/src/main/java/com/everyonesoftware/services/MainActivity.kt',import.meta.url),'utf8');
const settings=source.slice(source.indexOf('@Composable private fun SettingsScreen'));
test('Settings has Music version/check header, matched current card, and top-right offered version',()=>{
 assert.ok(settings.indexOf('Current Version:')<settings.indexOf('Text("Connection"'));
 assert.match(settings,/Row\(Modifier\.fillMaxWidth\(\)[^\n]*Arrangement\.SpaceBetween[\s\S]*?Current Version:[\s\S]*?Check now/);
 assert.match(settings,/Row\(Modifier\.fillMaxWidth\(\)[^\n]*Arrangement\.SpaceBetween[\s\S]*?Text\("Update available"[\s\S]*?Text\("Services \$\{release\.version\}"/);
 assert.match(settings,/No newer Android version is available\./);
 assert.match(settings,/model\.updateStatus == "Up to date"/);
 assert.doesNotMatch(settings,/Section\("Update available"\)/);
});
