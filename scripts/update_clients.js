const fs = require('fs');
const path = require('path');

const filePath = path.join(__dirname, '..', 'app', 'templates', 'clients.html');
let content = fs.readFileSync(filePath, 'utf8');

// 1. Replace button onclick
content = content.replace('openNewClientModal()', 'openClientModal()');

// 2. Replace the modal section
const oldModalStart = '<!-- Modal Placeholder -->';
const oldModalEnd = '<script>';

const newModal = `<!-- Client Modal (Create / Edit / Delete) -->
<div id="clientModal"
    class="fixed inset-0 z-[100] hidden bg-slate-900/40 backdrop-blur-sm flex items-center justify-center p-4 transition-all duration-300 opacity-0">
    <div class="bg-white w-full max-w-lg max-h-[90vh] rounded-2xl shadow-2xl transform scale-95 transition-all duration-300 overflow-hidden flex flex-col">
        <div class="px-6 py-5 border-b border-slate-100 flex items-center justify-between bg-slate-50/30 shrink-0">
            <div class="flex flex-col gap-0.5">
                <h3 id="clientModalTitle" class="text-sm font-black text-slate-900 uppercase tracking-widest">New Client</h3>
                <span id="clientModalSubtitle" class="text-[10px] font-bold text-slate-400 uppercase tracking-widest">Register a new customer profile</span>
            </div>
            <button onclick="closeClientModal()" class="text-slate-400 hover:text-slate-600 transition-colors">
                <i class="fas fa-times"></i>
            </button>
        </div>
        <div class="p-6 flex-1 overflow-y-auto sidebar-scrollbar">
            <form id="clientForm" class="space-y-5">
                <input type="hidden" name="id" id="clientIdField">

                <div class="space-y-1">
                    <label class="text-[10px] font-bold text-slate-500 uppercase tracking-wide">Full Name *</label>
                    <input type="text" name="name" id="clientNameField" required placeholder="Enter full name"
                        class="w-full text-xs font-semibold px-3 py-2.5 border border-slate-200 rounded-lg focus:ring-2 focus:ring-slate-900/5 focus:border-slate-400 outline-none transition-all">
                </div>

                <div class="grid grid-cols-2 gap-4">
                    <div class="space-y-1">
                        <label class="text-[10px] font-bold text-slate-500 uppercase tracking-wide">Phone *</label>
                        <input type="text" name="phone" id="clientPhoneField" required placeholder="e.g. 077..."
                            class="w-full text-xs font-semibold px-3 py-2.5 border border-slate-200 rounded-lg focus:ring-2 focus:ring-slate-900/5 focus:border-slate-400 outline-none transition-all">
                    </div>
                    <div class="space-y-1">
                        <label class="text-[10px] font-bold text-slate-500 uppercase tracking-wide">Email</label>
                        <input type="email" name="email" id="clientEmailField" placeholder="email@example.com"
                            class="w-full text-xs font-semibold px-3 py-2.5 border border-slate-200 rounded-lg focus:ring-2 focus:ring-slate-900/5 focus:border-slate-400 outline-none transition-all">
                    </div>
                </div>

                <div class="space-y-1">
                    <label class="text-[10px] font-bold text-slate-500 uppercase tracking-wide">Address / Location</label>
                    <input type="text" name="address" id="clientAddressField" placeholder="Street, City, Region"
                        class="w-full text-xs font-semibold px-3 py-2.5 border border-slate-200 rounded-lg focus:ring-2 focus:ring-slate-900/5 focus:border-slate-400 outline-none transition-all">
                </div>

                <div class="space-y-1">
                    <label class="text-[10px] font-bold text-slate-500 uppercase tracking-wide">Notes</label>
                    <textarea name="notes" id="clientNotesField" rows="3" placeholder="Additional information..."
                        class="w-full text-xs font-semibold px-3 py-2.5 border border-slate-200 rounded-lg focus:ring-2 focus:ring-slate-900/5 focus:border-slate-400 outline-none transition-all resize-none"></textarea>
                </div>

                <div id="deleteConfirmArea" class="hidden pt-3 border-t border-red-100">
                    <p class="text-[10px] font-bold text-rose-600 uppercase tracking-widest mb-3">
                        <i class="fas fa-exclamation-triangle mr-1"></i> Are you sure? This cannot be undone.
                    </p>
                    <div class="flex items-center gap-3">
                        <button type="button" onclick="cancelDelete()"
                            class="flex-1 py-2.5 rounded-xl text-xs font-black text-slate-500 bg-slate-50 hover:bg-slate-100 uppercase transition-all">
                            Cancel
                        </button>
                        <button type="button" onclick="confirmDelete()"
                            class="flex-[2] py-2.5 rounded-xl text-xs font-black text-white bg-rose-600 hover:bg-rose-700 uppercase transition-all flex items-center justify-center gap-2">
                            <i class="fas fa-trash"></i>
                            Delete Client
                        </button>
                    </div>
                </div>

                <div class="flex items-center gap-3 pt-2">
                    <button type="button" onclick="closeClientModal()"
                        class="flex-1 py-2.5 rounded-xl text-xs font-black text-slate-500 bg-slate-50 hover:bg-slate-100 uppercase transition-all">
                        Cancel
                    </button>
                    <button type="submit" id="clientSubmitBtn"
                        class="flex-[2] py-2.5 rounded-xl text-xs font-black text-white bg-slate-900 hover:bg-slate-800 uppercase shadow-lg transition-all flex items-center justify-center gap-2">
                        <i class="fas fa-plus"></i>
                        <span id="clientSubmitText">Create Client</span>
                    </button>
                </div>
            </form>
        </div>
    </div>
</div>

<script>`;

const oldModalIdx = content.indexOf(oldModalStart);
const scriptIdx = content.indexOf(oldModalEnd);
if (oldModalIdx !== -1 && scriptIdx !== -1) {
    content = content.substring(0, oldModalIdx) + newModal + content.substring(scriptIdx + oldModalEnd.length);
} else {
    console.error('Could not find modal markers');
    process.exit(1);
}

// 3. Add toast notification before </body> (if exists) or at the end
const toastHtml = `<!-- Toast Notification -->
<div id="toast" class="fixed top-6 right-6 z-[200] hidden">
    <div class="px-5 py-3 rounded-xl shadow-2xl border flex items-center gap-3 min-w-[280px] transform transition-all duration-300 translate-x-full opacity-0"
        id="toastInner">
        <i id="toastIcon" class="fas fa-check-circle text-sm"></i>
        <span id="toastMessage" class="text-[11px] font-black uppercase tracking-widest"></span>
    </div>
</div>

`;

const bodyEndIdx = content.indexOf('</body>');
if (bodyEndIdx !== -1) {
    content = content.substring(0, bodyEndIdx) + toastHtml + content.substring(bodyEndIdx);
} else {
    // Append before </html>
    const htmlEndIdx = content.indexOf('</html>');
    if (htmlEndIdx !== -1) {
        content = content.substring(0, htmlEndIdx) + toastHtml + content.substring(htmlEndIdx);
    }
}

fs.writeFileSync(filePath, content, 'utf8');
console.log('clients.html updated successfully');
