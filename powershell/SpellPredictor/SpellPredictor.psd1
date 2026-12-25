@{
    ModuleVersion = '0.1.0'
    GUID = '32c11e73-a1e6-469f-ba9e-1bcf67e9e243'
    Author = 'Spell contributors'
    CompanyName = 'Spell'
    Copyright = '(c) Spell contributors. All rights reserved.'
    Description = 'PSReadLine predictive IntelliSense for the spell command companion.'
    PowerShellVersion = '7.2'
    CompatiblePSEditions = @('Core')
    NestedModules = @('SpellPredictor.dll')
    FunctionsToExport = @()
    CmdletsToExport = @()
    VariablesToExport = @()
    AliasesToExport = @()
    PrivateData = @{
        PSData = @{
            Tags = @('spell', 'completion', 'PSReadLine', 'predictor')
            ProjectUri = 'https://github.com/spell-cli/spell'
        }
    }
}
